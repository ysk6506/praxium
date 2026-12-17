package kgread

import (
	"context"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/query"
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
	Detail            *SchemaDetail `json:"detail,omitempty"`
}

// schemaLister decides which names a call lists and how an entry looks.
type schemaLister struct {
	word string
	full bool
}

// keep tells whether a name, its description or one of its aliases holds the word (all of them hold the empty word).
func (l schemaLister) keep(name, desc string, aliases []string) bool {
	if l.word == "" {
		return true
	}
	for _, t := range append([]string{name, desc}, aliases...) {
		if strings.Contains(strings.ToLower(t), l.word) {
			return true
		}
	}
	return false
}

func (l schemaLister) entry(name, desc string) SchemaEntry {
	e := SchemaEntry{Name: name}
	if l.full {
		e.Description = desc
	}
	return e
}

func (l schemaLister) objectTypes(reg *model.Registry) []SchemaEntry {
	out := []SchemaEntry{}
	for _, t := range reg.ObjectTypes() {
		if t.Status != model.StatusActive && t.Status != "" || !l.keep(t.Name, t.Description, t.Aliases) {
			continue
		}
		e := l.entry(t.Name, t.Description)
		if l.full {
			if p, ok := reg.ObjectType(t.Parent); ok {
				e.Parent = p.Name
			}
			e.Layer = string(t.Layer)
		}
		out = append(out, e)
	}
	return out
}

func (l schemaLister) linkTypes(reg *model.Registry) []SchemaEntry {
	out := []SchemaEntry{}
	for _, t := range reg.LinkTypes() {
		if t.Status != model.StatusActive && t.Status != "" || !l.keep(t.Name, t.Description, t.Aliases) {
			continue
		}
		out = append(out, l.entry(t.Name, t.Description))
	}
	return out
}

func (l schemaLister) schemes(reg *model.Registry) []SchemaEntry {
	out := []SchemaEntry{}
	for _, c := range reg.IdentifierSchemes() {
		if l.keep(c.Name, c.Description, c.Aliases) {
			out = append(out, l.entry(c.Name, c.Description))
		}
	}
	return out
}

// Schema describes the model for a caller who reads the types and the sensitivities the scope says (the zero scope reads none: only the open attributes
// are described). It reads no KG; the model is the one the server holds.
func (s *Service) Schema(sc observe.Scope, in SchemaInput) SchemaData {
	reg := s.Registry
	if reg == nil {
		return SchemaData{ObjectTypes: []SchemaEntry{}, LinkTypes: []SchemaEntry{}, IdentifierSchemes: []SchemaEntry{}}
	}
	l := schemaLister{word: strings.ToLower(strings.TrimSpace(in.Name)), full: in.Full}
	out := SchemaData{ObjectTypes: l.objectTypes(reg), LinkTypes: l.linkTypes(reg), IdentifierSchemes: l.schemes(reg)}
	for _, list := range []*[]SchemaEntry{&out.ObjectTypes, &out.LinkTypes, &out.IdentifierSchemes} {
		sort.Slice(*list, func(i, j int) bool { return (*list)[i].Name < (*list)[j].Name })
	}
	if l.word != "" {
		out.Detail = s.schemaDetail(sc, strings.TrimSpace(in.Name))
	}
	return out
}

// schemaDetail reads one name in full when it is exactly the name of a type, a link type or a scheme.
func (s *Service) schemaDetail(sc observe.Scope, name string) *SchemaDetail {
	reg := s.Registry
	if t, ok := reg.ObjectTypeByName(name); ok {
		return s.typeDetail(sc, t)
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

// typeDetail describes a type. An attribute is described when it is open or when the caller reads it (the type is one it reads and the attribute is not
// above the grade its grants give it, the one judgement of every read of the KG); the others are counted and not named.
func (s *Service) typeDetail(sc observe.Scope, t model.ObjectType) *SchemaDetail {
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
		if p.EffectiveSensitivity() != model.SensitivityOpen && !sc.SeesAttribute(t.Name, p.Name) {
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

// DescribeModel is Schema for a KG a caller names (a route under /v1/kgs/{kg}): the KG has to be there and the caller has to read something of it, and the
// answer says which model it describes. The model is the one the server holds, which every KG is read by (ADR-0152); the attributes it names are those the
// caller reads in the KG (ADR-0213).
func (s *Service) DescribeModel(ctx context.Context, req Request, in SchemaInput) (Result[SchemaData], *Problem) {
	if p := s.ReadyKGs(); p != nil {
		return Result[SchemaData]{}, p
	}
	kg, err := s.KGs.GetKG(ctx, req.KG)
	if err != nil {
		return Result[SchemaData]{}, s.Refuse(req, err)
	}
	sc, p := s.ObserveScope(ctx, req)
	if p != nil {
		return Result[SchemaData]{}, p
	}
	meta := map[string]any{"as_of": map[string]any{"kg": kg.ID.String(), "kg_alias": query.AliasOf(kg), "generation": kg.Generation}}
	if s.Registry != nil {
		meta["model_version"] = s.Registry.ModelVersion()
		meta["model_hash"] = s.Registry.Hash().String()
	}
	return Result[SchemaData]{Data: s.Schema(sc, in), Meta: meta}, nil
}
