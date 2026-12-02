package ingestpgcheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/worldgen"
)

// The definitions and the files that carry every object of a generated world, of every type, each object by the identity key the
// development loader keys it by (adapter.devload: the first key of its type, in priority order, that the object can form; a context
// component is the object the link of the context leads to, keyed the same way). The objects of a type whose keys take the same path
// (the same key, and for a context the same parent type keyed the same way, up the chain) share a dataset and a feed; the feed's identity
// is that one key, with the parents nested as the mapping writes them, and its attributes are every property of the type the records
// give a value. A key with a set component is not what the new flow reads (ingestion-at-scale-identity.md), and an object that can form
// no other key is left out and named.

// ipcObj is an object of the truth, with its links out.
type ipcObj struct {
	rec worldgen.Record
	out []ipcEdge
	// keyed says that the loader keys the object; path is the way it does, written for the mapping, "" when a mapping cannot write it
	// (why says why). done says it was worked out.
	keyed bool
	path  string
	done  bool
	why   string
}

// ipcEdge is a link of the truth from an object.
type ipcEdge struct {
	typ string
	to  string
}

// ipcWorldModel is the truth read for the definitions.
type ipcWorldModel struct {
	reg     *model.Registry
	objects map[string]*ipcObj
	order   []string
	// into is the objects the links of a type lead from, by the object they lead to and the type.
	into map[string]map[string][]*ipcObj
	// keyOf is the key of each path (the key and the paths of the parents).
	keyOf map[string]ipcKeyPath
}

// ipcKeyPath is how the objects of a path are keyed: their type, the index of the key, and for a context component the link type and the
// path of the parent.
type ipcKeyPath struct {
	typ    model.ObjectType
	key    model.IdentityKey
	link   string
	parent string
}

// ipcReadWorld reads the truth.
func ipcReadWorld(reg *model.Registry, truth []byte) (*ipcWorldModel, error) {
	w := &ipcWorldModel{reg: reg, objects: map[string]*ipcObj{}, keyOf: map[string]ipcKeyPath{}, into: map[string]map[string][]*ipcObj{}}
	var links []worldgen.Record
	err := worldgen.ReadTruth(bytes.NewReader(truth), func(r *worldgen.Record) error {
		if r.Kind == "link" {
			links = append(links, *r)
			return nil
		}
		w.objects[r.ID] = &ipcObj{rec: *r}
		w.order = append(w.order, r.ID)
		return nil
	})
	for _, l := range links {
		if o := w.objects[l.From]; o != nil {
			o.out = append(o.out, ipcEdge{typ: l.Type, to: l.To})
			if w.into[l.To] == nil {
				w.into[l.To] = map[string][]*ipcObj{}
			}
			w.into[l.To][l.Type] = append(w.into[l.To][l.Type], o)
		}
	}
	return w, err
}

// ipcText is the text of a value of the truth, as the loader reads a key from it.
func ipcText(raw json.RawMessage) string {
	if len(raw) > 0 && raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
	}
	return string(raw)
}

// The reasons an object the loader keys is left out of the files: a mapping of the new flow cannot write the key it is keyed by.
const (
	ipcWhySet    = "a key with a set component"
	ipcWhyDeep   = "its parents nest deeper than a mapping may write"
	ipcWhyParent = "its parent is left out"
)

// resolve works out how the loader keys an object (the first key it can form) and the path a mapping writes it by.
func (w *ipcWorldModel) resolve(o *ipcObj) {
	if o.done {
		return
	}
	o.done = true
	id, err := kernel.ParseID[model.ObjectTypeKind](o.rec.Type)
	typ, ok := w.reg.ObjectType(id)
	switch {
	case o.rec.NotIngestible != "":
		o.why = "not ingestible"
		return
	case err != nil || !ok:
		o.why = "no type"
		return
	}
	o.why = "no key"
	for i, k := range w.reg.IdentityKeys(id) {
		path, formed, why := w.form(o, typ, i, k)
		if !formed {
			continue
		}
		o.keyed, o.path, o.why = true, path, why
		if why == "" && strings.Count(path, "<") > ingest.MaxContextDepth {
			o.path, o.why = "", ipcWhyDeep
		}
		return
	}
}

// form says whether the object forms the key as the loader forms it, and the path it is keyed by then; why is a reason a mapping of the
// new flow cannot write the key (the path is then "").
func (w *ipcWorldModel) form(o *ipcObj, typ model.ObjectType, i int, k model.IdentityKey) (string, bool, string) {
	if w.hasSet(k) {
		return "", w.setFormed(o, k), ipcWhySet
	}
	// a key of properties that also names a scheme is formed of its properties, as the loader forms it (ADR-0138)
	if len(k.Components) == 0 {
		sch, ok := w.reg.IdentifierScheme(k.Scheme)
		text, has := o.rec.Identifiers[k.Scheme.String()]
		if !ok || !has {
			return "", false, ""
		}
		if v, err := model.NormalizeValue(sch.Normalizer, text); err != nil || v == "" {
			return "", false, ""
		}
		return w.pathOf(ipcKeyPath{typ: typ, key: k}, i), true, ""
	}
	kp := ipcKeyPath{typ: typ, key: k}
	for _, c := range k.Components {
		switch {
		case !c.Property.IsZero():
			ref, ok := w.reg.Property(c.Property)
			raw, has := o.rec.Props[ref.Property.Name]
			if !ok || !has {
				return "", false, ""
			}
			if v, err := model.NormalizeValue(ref.Property.ValueType, ipcText(raw)); err != nil || v == "" {
				return "", false, ""
			}
		default:
			parent := w.contextOf(o, c.Context.String())
			if parent == nil {
				return "", false, ""
			}
			if w.resolve(parent); !parent.keyed {
				return "", false, ""
			}
			if parent.path == "" {
				return "", true, ipcWhyParent
			}
			kp.link, kp.parent = c.Context.String(), parent.path
		}
	}
	return w.pathOf(kp, i), true, ""
}

// hasSet says that a component of the key is a set.
func (w *ipcWorldModel) hasSet(k model.IdentityKey) bool {
	for _, c := range k.Components {
		if c.Set {
			return true
		}
	}
	return false
}

// setFormed says that the object forms a key with a set as the loader does: the links of the type (in the direction the component says)
// lead to objects the loader keys, as many as the component wants when it says. The other components of such a key are not looked at:
// the set keys of the standard model have none.
func (w *ipcWorldModel) setFormed(o *ipcObj, k model.IdentityKey) bool {
	for _, c := range k.Components {
		if !c.Set {
			continue
		}
		var far []*ipcObj
		if c.Incoming {
			far = w.into[o.rec.ID][c.Context.String()]
		} else {
			for _, l := range o.out {
				if l.typ == c.Context.String() {
					far = append(far, w.objects[l.to])
				}
			}
		}
		if len(far) == 0 || (c.Size > 0 && len(far) != c.Size) {
			return false
		}
		for _, m := range far {
			if m == nil {
				return false
			}
			if w.resolve(m); !m.keyed {
				return false
			}
		}
	}
	return true
}

// contextOf is the object the first link of the type leads to, as the loader takes it.
func (w *ipcWorldModel) contextOf(o *ipcObj, link string) *ipcObj {
	for _, l := range o.out {
		if l.typ == link {
			return w.objects[l.to]
		}
	}
	return nil
}

// pathOf names a path and keeps how it is keyed.
func (w *ipcWorldModel) pathOf(kp ipcKeyPath, i int) string {
	p := fmt.Sprintf("%s#%d", kp.typ.ID, i)
	if kp.parent != "" {
		p += "<" + kp.link + ":" + kp.parent + ">"
	}
	w.keyOf[p] = kp
	return p
}

// ipcGroup is the objects of one path: one dataset and one feed.
type ipcGroup struct {
	no    int
	path  string
	ids   []string
	props []string
}

// groups gives the paths of the objects the loader keys, in the order of their names, and the objects it does not, by reason.
func (w *ipcWorldModel) groups() ([]*ipcGroup, map[string]map[string]int) {
	by := map[string]*ipcGroup{}
	left := map[string]map[string]int{}
	for _, id := range w.order {
		o := w.objects[id]
		w.resolve(o)
		path := o.path
		if !o.keyed {
			continue // the loader leaves it out too
		}
		if path == "" {
			if left[o.rec.Type] == nil {
				left[o.rec.Type] = map[string]int{}
			}
			left[o.rec.Type][o.why]++
			continue
		}
		g := by[path]
		if g == nil {
			g = &ipcGroup{path: path}
			by[path] = g
		}
		g.ids = append(g.ids, id)
	}
	paths := make([]string, 0, len(by))
	for p := range by {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	out := make([]*ipcGroup, 0, len(paths))
	for i, p := range paths {
		g := by[p]
		g.no = i
		g.props = w.propsOf(g)
		out = append(out, g)
	}
	return out, left
}

// propsOf is the properties of the type the records of a group give a value to (a value the record marks unknown is no value).
func (w *ipcWorldModel) propsOf(g *ipcGroup) []string {
	kp := w.keyOf[g.path]
	has := map[string]bool{}
	for _, p := range w.reg.EffectiveProperties(kp.typ.ID) {
		has[p.Name] = ipcFlat(w.reg, p)
	}
	seen := map[string]bool{}
	for _, id := range g.ids {
		rec := w.objects[id].rec
		for name := range rec.Props {
			if has[name] && !ipcUnknown(rec, name) {
				seen[name] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// ipcFlat says that a value of the property fits a cell of a file: a list or a map does not (the compilation says so), and the comparison
// leaves such a property out on both sides.
func ipcFlat(reg *model.Registry, p model.Property) bool {
	vt, ok := reg.ValueType(p.ValueType)
	return ok && vt.Base != model.BaseList && vt.Base != model.BaseMap
}

// named says that the type of the group has the property name, which the column n maps.
func (w *ipcWorldModel) named(g *ipcGroup) bool {
	for _, p := range w.reg.EffectiveProperties(w.keyOf[g.path].typ.ID) {
		if p.Name == "name" {
			return true
		}
	}
	return false
}

// ipcName is the name the loader gives an object: its name, or else its truth id.
func ipcName(rec worldgen.Record) string {
	if raw, ok := rec.Props["name"]; ok {
		if s := strings.TrimSpace(ipcText(raw)); s != "" {
			return s
		}
	}
	return rec.ID
}

// ipcUnknown says that the record marks the value of the property unknown, which the loader writes as no value.
func ipcUnknown(rec worldgen.Record, name string) bool {
	for _, u := range rec.Unknown {
		if u == name {
			return true
		}
	}
	return false
}

// identity is the identity of the feed of a path, with the columns of its key named under the prefix, and the columns it reads.
func (w *ipcWorldModel) identity(path, prefix string) (map[string]any, []string) {
	kp := w.keyOf[path]
	if len(kp.key.Components) == 0 {
		sch, _ := w.reg.IdentifierScheme(kp.key.Scheme)
		col := prefix + "s"
		return map[string]any{"scheme": sch.Name, "column": col}, []string{col}
	}
	var comps []any
	var cols []string
	for i, c := range kp.key.Components {
		if !c.Property.IsZero() {
			ref, _ := w.reg.Property(c.Property)
			col := fmt.Sprintf("%sp%d", prefix, i)
			comps = append(comps, map[string]any{"property": ref.Property.Name, "column": col})
			cols = append(cols, col)
			continue
		}
		lt, _ := w.reg.LinkType(c.Context)
		pkp := w.keyOf[kp.parent]
		pid, pcols := w.identity(kp.parent, fmt.Sprintf("%sc%d_", prefix, i))
		comps = append(comps, map[string]any{"context": lt.Name, "parent": map[string]any{"object_type": pkp.typ.Name, "identity": pid}})
		cols = append(cols, pcols...)
	}
	ident := map[string]any{"components": comps}
	if !kp.key.Scheme.IsZero() {
		// the key of the model also names a scheme: the mapping names it with the components (ADR-0138)
		sch, _ := w.reg.IdentifierScheme(kp.key.Scheme)
		ident["scheme"] = sch.Name
	}
	return ident, cols
}

// keyValues fills the columns of the key of an object under the prefix.
func (w *ipcWorldModel) keyValues(o *ipcObj, prefix string, row map[string]json.RawMessage) {
	kp := w.keyOf[o.path]
	if len(kp.key.Components) == 0 {
		v, _ := json.Marshal(o.rec.Identifiers[kp.key.Scheme.String()])
		row[prefix+"s"] = v
		return
	}
	for i, c := range kp.key.Components {
		if !c.Property.IsZero() {
			ref, _ := w.reg.Property(c.Property)
			row[fmt.Sprintf("%sp%d", prefix, i)] = o.rec.Props[ref.Property.Name]
			continue
		}
		w.keyValues(w.contextOf(o, c.Context.String()), fmt.Sprintf("%sc%d_", prefix, i), row)
	}
}

// definitions are the source, the mapping and the files of the groups.
func (w *ipcWorldModel) definitions(groups []*ipcGroup) (source, mapping string, files ipcFiles) {
	files = ipcFiles{}
	var datasets, feeds []any
	for _, g := range groups {
		ds := fmt.Sprintf("ds_%03d", g.no)
		ident, keyCols := w.identity(g.path, "k_")
		cols := []any{map[string]any{"name": "id"}, map[string]any{"name": "n", "optional": true}}
		for _, c := range keyCols {
			cols = append(cols, map[string]any{"name": c, "optional": true})
		}
		attrs := []any{}
		if w.named(g) {
			// the loader names an object by its name, or else by its truth id; the column n gives the same name
			attrs = append(attrs, map[string]any{"attribute": "name", "column": "n"})
		}
		for _, p := range g.props {
			if p == "name" {
				continue
			}
			col := "a_" + p
			cols = append(cols, map[string]any{"name": col, "optional": true})
			attrs = append(attrs, map[string]any{"attribute": p, "column": col})
		}
		datasets = append(datasets, map[string]any{"id": ds, "parser": "json_lines", "natural_key": []string{"id"}, "columns": cols})
		feeds = append(feeds, map[string]any{"id": fmt.Sprintf("f_%03d", g.no), "dataset": ds, "object_type": w.keyOf[g.path].typ.Name,
			"creates_objects": true, "retires_objects": true, "basis": "observed", "attributes": attrs, "identity": []any{ident}})
		files[ds] = w.rows(g)
	}
	src, _ := json.Marshal(map[string]any{"id": "src_world", "name": "world", "adapter": "file", "datasets": datasets})
	mp, _ := json.Marshal(map[string]any{"feeds": feeds})
	return string(src), string(mp), files
}

// rows is the file of a group: a JSON line for each object, its truth id, its key and its values.
func (w *ipcWorldModel) rows(g *ipcGroup) string {
	var b strings.Builder
	for _, id := range g.ids {
		o := w.objects[id]
		row := map[string]json.RawMessage{}
		row["id"], _ = json.Marshal(id)
		w.keyValues(o, "k_", row)
		if w.named(g) {
			row["n"], _ = json.Marshal(ipcName(o.rec))
		}
		for _, p := range g.props {
			if v, ok := o.rec.Props[p]; ok && !ipcUnknown(o.rec, p) && p != "name" {
				row["a_"+p] = v
			}
		}
		line, _ := json.Marshal(row)
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.String()
}
