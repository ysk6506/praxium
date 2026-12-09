package kgread

import (
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The description of the schema an agent reads before it asks (REQ-589, REQ-596; query-execution.md 4, query-schema.md 7). The model is the
// same one the REST lists of the types read; this gives it in pieces that fit a model's context: a list of names, the names that match a
// word, or one type with its properties and the links it may have, cut by the grade of the caller.

// SchemaInput is what is asked of the schema: Name is a word to look for, or the exact name of a type, a link type or a scheme to read in
// full; Full says that a list gives descriptions and not only names.
type SchemaInput struct {
	Name string
	Full bool
}

// SchemaEntry is one name of a list, with its description when the answer is full.
type SchemaEntry struct {
	Name        string `json:"name"`
	Parent      string `json:"parent,omitempty"`
	Layer       string `json:"layer,omitempty"`
	Description string `json:"description,omitempty"`
}

// SchemaProperty is a property a type has.
type SchemaProperty struct {
	Name        string   `json:"name"`
	ValueType   string   `json:"value_type"`
	Unit        *string  `json:"unit"`
	EnumValues  []string `json:"enum_values"`
	Required    bool     `json:"required"`
	Description string   `json:"description"`
}

// SchemaLinkRule says which link type may join the type to which other end, and how a query joins them.
type SchemaLinkRule struct {
	LinkType    string `json:"link_type"`
	Direction   string `json:"direction"`
	Peer        string `json:"peer"`
	Cardinality string `json:"cardinality"`
	Example     string `json:"example"`
}

// SchemaDetail is one name read in full. Kind is object_type, link_type or identifier_scheme.
type SchemaDetail struct {
	Kind        string           `json:"kind"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Parent      *string          `json:"parent"`
	Layer       *string          `json:"layer"`
	Traits      []string         `json:"traits"`
	Properties  []SchemaProperty `json:"properties"`
	LinkRules   []SchemaLinkRule `json:"link_rules"`
	// HiddenProperties is how many properties the grade of the caller leaves out.
	HiddenProperties int `json:"hidden_properties"`
}

// SchemaData is the answer: the lists of names (all of them, or those that match the word), and the detail when the name is exactly one.
type SchemaData struct {
	ObjectTypes       []SchemaEntry `json:"object_types"`
	LinkTypes         []SchemaEntry `json:"link_types"`
	IdentifierSchemes []SchemaEntry `json:"identifier_schemes"`
	Detail            *SchemaDetail `json:"detail"`
}

// Schema describes the model for a caller. It reads no KG; the model is the one the server holds.
func (s *Service) Schema(_ access.Subject, in SchemaInput) SchemaData {
	reg := s.Registry
	word := strings.ToLower(strings.TrimSpace(in.Name))
	out := SchemaData{ObjectTypes: []SchemaEntry{}, LinkTypes: []SchemaEntry{}, IdentifierSchemes: []SchemaEntry{}}
	if reg == nil {
		return out
	}
	keep := func(name, desc string, aliases []string) bool {
		if word == "" {
			return true
		}
		for _, t := range append([]string{name, desc}, aliases...) {
			if strings.Contains(strings.ToLower(t), word) {
				return true
			}
		}
		return false
	}
	entry := func(name, desc string) SchemaEntry {
		e := SchemaEntry{Name: name}
		if in.Full {
			e.Description = desc
		}
		return e
	}
	for _, t := range reg.ObjectTypes() {
		if t.Status != model.StatusActive && t.Status != "" || !keep(t.Name, t.Description, t.Aliases) {
			continue
		}
		e := entry(t.Name, t.Description)
		if in.Full {
			if p, ok := reg.ObjectType(t.Parent); ok {
				e.Parent = p.Name
			}
			e.Layer = string(t.Layer)
		}
		out.ObjectTypes = append(out.ObjectTypes, e)
	}
	for _, l := range reg.LinkTypes() {
		if l.Status != model.StatusActive && l.Status != "" || !keep(l.Name, l.Description, l.Aliases) {
			continue
		}
		out.LinkTypes = append(out.LinkTypes, entry(l.Name, l.Description))
	}
	for _, c := range reg.IdentifierSchemes() {
		if keep(c.Name, c.Description, c.Aliases) {
			out.IdentifierSchemes = append(out.IdentifierSchemes, entry(c.Name, c.Description))
		}
	}
	for _, list := range []*[]SchemaEntry{&out.ObjectTypes, &out.LinkTypes, &out.IdentifierSchemes} {
		sort.Slice(*list, func(i, j int) bool { return (*list)[i].Name < (*list)[j].Name })
	}
	if word != "" {
		out.Detail = s.schemaDetail(strings.TrimSpace(in.Name))
	}
	return out
}

// schemaDetail reads one name in full when it is exactly the name of a type, a link type or a scheme.
func (s *Service) schemaDetail(name string) *SchemaDetail {
	reg := s.Registry
	if t, ok := reg.ObjectTypeByName(name); ok {
		return s.typeDetail(t)
	}
	if l, ok := reg.LinkTypeByName(name); ok {
		d := &SchemaDetail{Kind: "link_type", Name: l.Name, Description: l.Description, Traits: []string{}, Properties: []SchemaProperty{}, LinkRules: []SchemaLinkRule{}}
		for _, b := range l.Bindings {
			d.LinkRules = append(d.LinkRules, SchemaLinkRule{LinkType: l.Name, Direction: "out", Peer: s.endName(b.To),
				Cardinality: string(b.Cardinality), Example: joinExample(s.endName(b.From), l.Name, s.endName(b.To))})
		}
		return d
	}
	if c, ok := reg.IdentifierSchemeByName(name); ok {
		return &SchemaDetail{Kind: "identifier_scheme", Name: c.Name, Description: c.Description, Traits: []string{}, Properties: []SchemaProperty{}, LinkRules: []SchemaLinkRule{}}
	}
	return nil
}

func (s *Service) typeDetail(t model.ObjectType) *SchemaDetail {
	reg := s.Registry
	d := &SchemaDetail{Kind: "object_type", Name: t.Name, Description: t.Description, Traits: []string{}, Properties: []SchemaProperty{}, LinkRules: []SchemaLinkRule{}}
	if p, ok := reg.ObjectType(t.Parent); ok {
		d.Parent = &p.Name
	}
	layer := string(t.Layer)
	d.Layer = &layer
	for _, id := range t.Traits {
		if tr, ok := reg.Trait(id); ok {
			d.Traits = append(d.Traits, tr.Name)
		}
	}
	for _, p := range reg.EffectiveProperties(t.ID) {
		if p.EffectiveSensitivity() != model.SensitivityOpen {
			d.HiddenProperties++
			continue
		}
		d.Properties = append(d.Properties, SchemaProperty{Name: p.Name, ValueType: p.ValueType.String(), Unit: Opt(p.Unit), EnumValues: Strs(p.EnumValues),
			Required: p.Required, Description: p.Description})
	}
	all := make([]string, 0)
	for _, o := range reg.ObjectTypes() {
		all = append(all, o.ID.String())
	}
	for _, l := range reg.LinkTypes() {
		for _, b := range l.Bindings {
			from, to := contains(Covered(reg, all, b.From), t.ID.String()), contains(Covered(reg, all, b.To), t.ID.String())
			if from {
				d.LinkRules = append(d.LinkRules, SchemaLinkRule{LinkType: l.Name, Direction: "out", Peer: s.endName(b.To), Cardinality: string(b.Cardinality),
					Example: joinExample(t.Name, l.Name, s.endName(b.To))})
			}
			if to {
				d.LinkRules = append(d.LinkRules, SchemaLinkRule{LinkType: l.Name, Direction: "in", Peer: s.endName(b.From), Cardinality: string(b.Cardinality),
					Example: joinExample(s.endName(b.From), l.Name, t.Name)})
			}
		}
	}
	sort.Slice(d.LinkRules, func(i, j int) bool {
		a, b := d.LinkRules[i], d.LinkRules[j]
		return a.LinkType+a.Direction+a.Peer < b.LinkType+b.Direction+b.Peer
	})
	return d
}

// endName names an end of a binding: the type or the trait, or "any".
func (s *Service) endName(e model.Endpoint) string {
	switch e.Kind {
	case model.EndpointType:
		for _, t := range s.Registry.ObjectTypes() {
			if t.ID.String() == e.Ref {
				return t.Name
			}
		}
	case model.EndpointTrait:
		for _, t := range s.Registry.Traits() {
			if t.ID.String() == e.Ref {
				return "trait " + t.Name
			}
		}
	}
	return "any"
}

// joinExample is the sentence that shows the direction of a join, the place where a query of the graph goes wrong (query-schema.md 7).
func joinExample(from, link, to string) string {
	return from + ".id = " + link + ".src AND " + link + ".dst = " + to + ".id"
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
