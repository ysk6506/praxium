package defkinds

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// A rule says what a Go type cannot: the values a field is limited to, its default, its bounds and a sentence for a field that has no comment.
// A rule is kept for the field "package.Type.json_name"; the test of the schemas fails for a rule that names no field.
type rule struct {
	Describe string
	Enum     []string
	ItemEnum []string
	Default  any
	Min, Max *float64
	MinLen   *int
	MaxLen   *int
	Pattern  string
	Format   string
	Example  any
	// Optional makes a field that has no omitempty not required; Required makes one that has it required.
	Optional, Required bool
}

func num(v float64) *float64 { return &v }
func count(v int) *int       { return &v }

// generator makes the schemas of the Go types that a document reads into: one component for each struct, named after it.
type generator struct {
	rules   map[string]rule
	used    map[string]bool // rules that named a field
	out     map[string]any
	named   map[reflect.Type]string
	owner   map[string]reflect.Type
	missing []string
	skip    map[string]bool
	root    map[reflect.Type]string
}

func newGenerator(rules map[string]rule, skip map[string]bool, roots map[reflect.Type]string) *generator {
	return &generator{rules: rules, used: map[string]bool{}, out: map[string]any{}, named: map[reflect.Type]string{}, owner: map[string]reflect.Type{}, skip: skip, root: roots}
}

// componentName is the name of the component of a struct: the one a root was given, else Def and the name of the type, with the package for
// a type outside the ingestion.
func (g *generator) componentName(t reflect.Type) string {
	if n, ok := g.root[t]; ok {
		return n
	}
	pkg := t.PkgPath()[strings.LastIndex(t.PkgPath(), "/")+1:]
	if pkg == "ingest" {
		return "Def" + t.Name()
	}
	return "Def" + strings.ToUpper(pkg[:1]) + pkg[1:] + t.Name()
}

func isID(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && strings.HasPrefix(t.Name(), "ID[")
}

// typeSchema is the schema of a type; a struct is a reference to its component.
func (g *generator) typeSchema(t reflect.Type) map[string]any {
	switch {
	case isID(t):
		return map[string]any{"type": "string"}
	case t.Kind() == reflect.Pointer:
		return g.typeSchema(t.Elem())
	case t.Kind() == reflect.String:
		return map[string]any{"type": "string"}
	case t.Kind() >= reflect.Int && t.Kind() <= reflect.Uint64:
		return map[string]any{"type": "integer"}
	case t.Kind() == reflect.Float32 || t.Kind() == reflect.Float64:
		return map[string]any{"type": "number"}
	case t.Kind() == reflect.Bool:
		return map[string]any{"type": "boolean"}
	case t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8:
		return map[string]any{}
	case t.Kind() == reflect.Slice || t.Kind() == reflect.Array:
		return map[string]any{"type": "array", "items": g.typeSchema(t.Elem())}
	case t.Kind() == reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": g.typeSchema(t.Elem())}
	case t.Kind() == reflect.Interface:
		return map[string]any{}
	case t.Kind() == reflect.Struct:
		return map[string]any{"$ref": "#/components/schemas/" + g.component(t)}
	}
	panic(fmt.Sprintf("defkinds: no schema for the type %s", t))
}

// component makes the schema of a struct (once) and gives its name.
func (g *generator) component(t reflect.Type) string {
	if name, ok := g.named[t]; ok {
		return name
	}
	name := g.componentName(t)
	if other, ok := g.owner[name]; ok && other != t {
		panic(fmt.Sprintf("defkinds: %s and %s are both %s", other, t, name))
	}
	g.named[t], g.owner[name] = name, t
	docs := docsOf(t.PkgPath())
	schema := map[string]any{"type": "object", "additionalProperties": false}
	if d := docs.typeDoc(t); d != "" {
		schema["description"] = d
	}
	g.out[name] = schema
	props := map[string]any{}
	var required []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		jsonName, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || jsonName == "-" || jsonName == "" || g.skip[t.String()+"."+jsonName] {
			continue
		}
		key := t.String() + "." + jsonName
		r, hasRule := g.rules[key]
		if hasRule {
			g.used[key] = true
		}
		fs := g.typeSchema(f.Type)
		desc := r.Describe
		if desc == "" {
			desc = docs.fieldDoc(t, f.Name)
		}
		if desc == "" {
			g.missing = append(g.missing, key)
		} else {
			fs["description"] = desc
		}
		applyRule(fs, r)
		props[jsonName] = fs
		if (!strings.Contains(opts, "omitempty") && !r.Optional || r.Required) && f.Type.Kind() != reflect.Pointer {
			required = append(required, jsonName)
		}
	}
	schema["properties"] = props
	if len(required) > 0 {
		schema["required"] = required
	}
	return name
}

func applyRule(fs map[string]any, r rule) {
	setEnum := func(target map[string]any, values []string) {
		list := make([]any, len(values))
		for i, v := range values {
			list[i] = v
		}
		target["enum"] = list
	}
	if r.Enum != nil {
		setEnum(fs, r.Enum)
	}
	if r.ItemEnum != nil {
		if items, ok := fs["items"].(map[string]any); ok {
			setEnum(items, r.ItemEnum)
		}
	}
	if r.Default != nil {
		fs["default"] = r.Default
	}
	if r.Min != nil {
		fs["minimum"] = *r.Min
	}
	if r.Max != nil {
		fs["maximum"] = *r.Max
	}
	if r.MinLen != nil {
		fs["minLength"] = *r.MinLen
	}
	if r.MaxLen != nil {
		fs["maxLength"] = *r.MaxLen
	}
	if r.Pattern != "" {
		fs["pattern"] = r.Pattern
	}
	if r.Format != "" {
		fs["format"] = r.Format
	}
	if r.Example != nil {
		fs["example"] = r.Example
	}
}

// staleRules are the rules that name no field of the types.
func (g *generator) staleRules() []string {
	var out []string
	for key := range g.rules {
		if !g.used[key] {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

// marshalSchemas writes components in the form of a part of the contract.
func marshalSchemas(schemas map[string]any) ([]byte, error) {
	doc := map[string]any{"components": map[string]any{"schemas": schemas}}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
