package query

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Filter operations of kg-queries.md 3.
const (
	OpEquals = "equals"
	OpIn     = "in"
	OpPrefix = "prefix"
	OpRange  = "range"
)

// AttrFilter is one condition on a versioned attribute. Values has one entry
// for equals and prefix, any number for in, and for range the lower and the
// upper bound (either may be empty).
type AttrFilter struct {
	Name   string
	Op     string
	Values []string
}

// IdentifierFilter finds the object an identifier names.
type IdentifierFilter struct {
	Scheme string
	Value  string
}

// FindInput is the input of find (kg-queries.md 3). Conditions are joined by and.
type FindInput struct {
	Common
	ObjectType string
	// IncludeSubtypes defaults to true.
	IncludeSubtypes *bool
	Trait           string
	Attributes      []AttrFilter
	Identifier      *IdentifierFilter
	// Text matches the display name and the string attributes the caller may read, ignoring case; a deprecated
	// attribute is not looked at (ADR-0163).
	Text string
	// ScopeID is refused: stored scopes do not exist yet.
	ScopeID string
	// Sort is the order of the items: the fields of an item (object_id, display_name, object_type) or an attribute that every type which may match has. Nothing
	// keeps the order of the object ids. The id of the object is always the last key (REQ-1304).
	Sort []SortKey
	// Fields are the attributes whose values the items carry, in the form get gives them: masked above the grade of the caller and the object, stale and valueless
	// when too old, and counted as read (REQ-1305).
	Fields []string
	// CountsByType asks for counts_by_type with the items shape too (the summary shape always has it, ADR-0241).
	CountsByType bool
}

// MaxFindFields is how many attributes an item of find carries at most.
const MaxFindFields = 20

// TypeCount is the number of matching objects of one type.
type TypeCount struct {
	ObjectType string `json:"object_type"`
	Count      int    `json:"count"`
	// CountRelation is "gte" when Count is only the cap (total_cap) and more match; empty is "eq" (ADR-0241).
	CountRelation string `json:"count_relation"`
}

// FindItem is one matching object.
type FindItem struct {
	ObjectID    string   `json:"object_id"`
	ObjectType  string   `json:"object_type"`
	DisplayName string   `json:"display_name"`
	MatchedOn   []string `json:"matched_on"`
	// Attributes are the attributes the question asked for in Fields that the object has, in the order of the properties.
	Attributes []AttributeValue `json:"attributes,omitempty"`
}

// WantsCounts says whether the answer carries counts_by_type: the summary shape always does, the items shape only when asked.
func (in FindInput) WantsCounts() bool { return in.Shape != ShapeItems || in.CountsByType }

type attrSpec struct {
	no   int
	prop model.Property
}

type attrCond struct {
	AttrFilter
	byType map[int]attrSpec
}

type findPlan struct {
	types     map[int]bool
	traits    map[int]bool
	attrs     []attrCond
	idents    map[graph.ObjectID]bool
	identName string
	text      string
	sorts     []sortPlan
	fields    map[string]bool
}

// sortPlan is one key of the sort in the terms of the model: the fixed field, or the attribute with its property in each type that may match.
type sortPlan struct {
	key    SortKey
	class  SortClass
	byType map[int]attrSpec
}

// Find answers find over the snapshot the input names.
func (e *Engine) Find(ctx context.Context, in FindInput, f ReadFilter) (Answer[FindData], error) {
	var zero Answer[FindData]
	if in.ScopeID != "" {
		return zero, kernel.Errorf(CodeScopeUnsupported, "scope_id needs stored scopes, which do not exist yet")
	}
	fp := fingerprint("find", in.ObjectType, in.IncludeSubtypes == nil || *in.IncludeSubtypes, in.Trait, attrParts(in.Attributes),
		identPart(in.Identifier), in.Text, in.View, in.KGVersionID, seqPart(in.ChangeSeq), in.Shape, SortParts(in.Sort), NamesPart(in.Fields))
	r, err := e.open(ctx, in.Common, fp, f)
	if err != nil {
		return zero, err
	}
	plan, err := e.planFind(ctx, r, in)
	if err != nil {
		return zero, err
	}
	data, rc, err := e.runFind(ctx, r, plan, fp, in.Fields, in.WantsCounts())
	if err != nil {
		return zero, err
	}
	env, err := e.envelope(ctx, r, rc)
	if err != nil {
		return zero, err
	}
	return Answer[FindData]{Meta: env, Data: data}, nil
}

func attrParts(fs []AttrFilter) []any {
	out := []any{}
	for _, a := range fs {
		vals := []any{}
		for _, v := range a.Values {
			vals = append(vals, v)
		}
		out = append(out, []any{a.Name, a.Op, vals})
	}
	return out
}

func identPart(i *IdentifierFilter) []any {
	if i == nil {
		return []any{}
	}
	return []any{i.Scheme, i.Value}
}

func seqPart(s *int64) string {
	if s == nil {
		return ""
	}
	return strconv.FormatInt(*s, 10)
}

func (e *Engine) planFind(ctx context.Context, r *read, in FindInput) (*findPlan, error) {
	p := &findPlan{text: strings.ToLower(in.Text)}
	candidates, err := e.planTypes(p, in)
	if err != nil {
		return nil, err
	}
	if err := e.planTrait(p, in.Trait, candidates); err != nil {
		return nil, err
	}
	for _, a := range in.Attributes {
		c, err := e.planAttr(a, candidates, r.filter)
		if err != nil {
			return nil, err
		}
		p.attrs = append(p.attrs, c)
	}
	if in.Identifier != nil {
		if err := e.planIdentifier(ctx, r, p, *in.Identifier); err != nil {
			return nil, err
		}
	}
	if err := e.planSort(p, in, candidates, r.filter); err != nil {
		return nil, err
	}
	if err := e.planFields(p, in, candidates); err != nil {
		return nil, err
	}
	return p, nil
}

// matchable are the types a row of the answer may be of: the types the question names, narrowed by the trait and by the attributes the conditions name.
func (p *findPlan) matchable(candidates []*typeInfo) []*typeInfo {
	var out []*typeInfo
	for _, t := range candidates {
		if p.traits != nil && !p.traits[t.typ.TypeNo] {
			continue
		}
		ok := true
		for _, c := range p.attrs {
			if _, has := c.byType[t.typ.TypeNo]; !has {
				ok = false
			}
		}
		if ok {
			out = append(out, t)
		}
	}
	return out
}

// planSort resolves the keys of the sort. An attribute must be one every type that may match has, so that the order does not depend on which types the objects
// are of.
func (e *Engine) planSort(p *findPlan, in FindInput, candidates []*typeInfo, f ReadFilter) error {
	if err := CheckSortKeys(in.Sort); err != nil {
		return err
	}
	types := p.matchable(candidates)
	for _, k := range in.Sort {
		sp := sortPlan{key: k}
		switch k.Field {
		case SortObjectID, SortDisplayName, SortObjectType:
		default:
			var props []model.Property
			missing := len(types) == 0
			sp.byType = map[int]attrSpec{}
			for _, t := range types {
				prop, ok := t.byName[k.Field]
				if !ok {
					missing = true
					break
				}
				props = append(props, prop)
				sp.byType[t.typ.TypeNo] = attrSpec{no: prop.AttrNo, prop: prop}
			}
			class, err := SortAttribute(k.Field, props, missing, e.types.kindOf, f.Floor())
			if err != nil {
				return err
			}
			sp.class = class
		}
		p.sorts = append(p.sorts, sp)
	}
	return nil
}

// planFields checks the attributes the items carry: each is one the types that may match have, or a field of an item, which an item carries anyway.
func (e *Engine) planFields(p *findPlan, in FindInput, candidates []*typeInfo) error {
	if len(in.Fields) > MaxFindFields {
		return kernel.Errorf(CodeFieldsUnknown, "an item carries at most %d attributes, not %d", MaxFindFields, len(in.Fields))
	}
	if len(in.Fields) == 0 {
		return nil
	}
	p.fields = map[string]bool{}
	types := p.matchable(candidates)
	for _, name := range in.Fields {
		if IsBaseField(name) {
			continue
		}
		known := false
		for _, t := range types {
			if prop, ok := t.byName[name]; ok {
				known = true
				p.fields[prop.Name] = true
			}
		}
		if !known {
			return kernel.Errorf(CodeFieldsUnknown, "no attribute %q on the chosen types", name)
		}
	}
	if len(p.fields) == 0 {
		p.fields = nil
	}
	return nil
}

// planTypes fills the type set of the plan and returns the types a condition on attributes may name.
func (e *Engine) planTypes(p *findPlan, in FindInput) ([]*typeInfo, error) {
	if in.ObjectType == "" {
		return e.types.all, nil
	}
	root, ok := e.types.byName[in.ObjectType]
	if !ok {
		return nil, inputf("object_type", "no object type %q", in.ObjectType)
	}
	p.types = map[int]bool{}
	sub := in.IncludeSubtypes == nil || *in.IncludeSubtypes
	var candidates []*typeInfo
	for _, t := range e.types.all {
		if t.typ.ID == root.typ.ID || sub && t.ancestors[root.typ.ID] {
			p.types[t.typ.TypeNo] = true
			candidates = append(candidates, t)
		}
	}
	return candidates, nil
}

func (e *Engine) planTrait(p *findPlan, name string, candidates []*typeInfo) error {
	if name == "" {
		return nil
	}
	tr, ok := e.reg.TraitByName(name)
	if !ok {
		return inputf("trait", "no trait %q", name)
	}
	p.traits = map[int]bool{}
	for _, t := range candidates {
		if t.traits[tr.ID] {
			p.traits[t.typ.TypeNo] = true
		}
	}
	return nil
}

// checkOp refuses an operation outside the four, or one with the wrong number of values.
func checkOp(a AttrFilter) error {
	switch a.Op {
	case OpEquals, OpPrefix:
		if len(a.Values) != 1 {
			return inputf("attributes", "%s on %q takes one value", a.Op, a.Name)
		}
	case OpIn:
		if len(a.Values) == 0 {
			return inputf("attributes", "in on %q takes at least one value", a.Name)
		}
	case OpRange:
		if len(a.Values) != 2 || a.Values[0] == "" && a.Values[1] == "" {
			return inputf("attributes", "range on %q takes a lower and an upper bound, one of them may be empty", a.Name)
		}
	default:
		return kernel.Errorf(CodeFilterOp, "operation %q is not equals, in, prefix or range", a.Op)
	}
	return nil
}

func (e *Engine) planAttr(a AttrFilter, candidates []*typeInfo, f ReadFilter) (attrCond, error) {
	c := attrCond{AttrFilter: a, byType: map[int]attrSpec{}}
	if err := checkOp(a); err != nil {
		return c, err
	}
	for _, t := range candidates {
		prop, ok := t.byName[a.Name]
		if !ok {
			continue
		}
		if prop.EffectiveHistory() == model.HistoryVolatile {
			return c, kernel.Errorf(CodeVolatileFilter, "attribute %q is volatile; filters on volatile attributes are not served yet", a.Name)
		}
		if SensitivityRank(prop.EffectiveSensitivity()) > SensitivityRank(f.Floor()) {
			return c, kernel.Errorf(CodeHiddenFilter, "attribute %q is above what the caller may read", a.Name)
		}
		if prop.IsDeprecated() {
			return c, kernel.Errorf(CodeDeprecatedFilter, "attribute %q is deprecated: it is no longer filtered on; its values stay in the detail of an object and in the history", a.Name)
		}
		c.byType[t.typ.TypeNo] = attrSpec{no: prop.AttrNo, prop: prop}
	}
	if len(c.byType) == 0 {
		return c, kernel.Errorf(CodeFilterField, "no attribute %q on the chosen types", a.Name)
	}
	return c, nil
}

func (e *Engine) planIdentifier(ctx context.Context, r *read, p *findPlan, id IdentifierFilter) error {
	scheme, ok := e.reg.IdentifierSchemeByName(id.Scheme)
	if !ok {
		return inputf("identifier.scheme", "no identifier scheme %q; the schemes are: %s", id.Scheme, strings.Join(e.reg.IdentifierSchemeNames(), ", "))
	}
	recs, err := r.snap.Identifiers(ctx, scheme.ID.String(), TidyIdentifier(scheme, id.Value))
	if err != nil {
		return err
	}
	p.idents = map[graph.ObjectID]bool{}
	p.identName = scheme.Name
	for _, rec := range recs {
		p.idents[rec.Object] = true
	}
	return nil
}

func versionOf(info graph.SnapshotInfo) string {
	if info.Version.IsZero() {
		return ""
	}
	return info.Version.String()
}

func sortedCounts(m map[string]int) []TypeCount {
	out := make([]TypeCount, 0, len(m))
	for t, n := range m {
		out = append(out, TypeCount{ObjectType: t, Count: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ObjectType < out[j].ObjectType })
	return out
}

// matchFind judges one row against the plan and says on what it matched.
func (e *Engine) matchFind(r *read, p *findPlan, row graph.ObjectRow) ([]string, bool) {
	if p.types != nil && !p.types[row.TypeNo] || p.traits != nil && !p.traits[row.TypeNo] {
		return nil, false
	}
	if p.idents != nil && !p.idents[row.ID] {
		return nil, false
	}
	var cap model.Sensitivity
	capKnown := false
	capOf := func() model.Sensitivity {
		if !capKnown {
			cap, capKnown = e.judge(r, row).Cap, true
		}
		return cap
	}
	for _, c := range p.attrs {
		if !e.attrMatches(r, c, row, capOf) {
			return nil, false
		}
	}
	if p.text != "" && !e.textMatches(r, p.text, row, capOf()) {
		return nil, false
	}
	return matchedOn(p), true
}

// matchedOn names the conditions of the plan; a row that got this far met all of them.
func matchedOn(p *findPlan) []string {
	on := []string{}
	if p.types != nil {
		on = append(on, "object_type")
	}
	if p.traits != nil {
		on = append(on, "trait")
	}
	for _, c := range p.attrs {
		on = append(on, "attribute:"+c.Name)
	}
	if p.idents != nil {
		on = append(on, "identifier:"+p.identName)
	}
	if p.text != "" {
		on = append(on, "text")
	}
	return on
}

func (e *Engine) attrMatches(r *read, c attrCond, row graph.ObjectRow, capOf func() model.Sensitivity) bool {
	spec, ok := c.byType[row.TypeNo]
	if !ok {
		return false
	}
	a, has := row.Attrs[spec.no]
	if !has || !r.designed(a.Basis) {
		return false
	}
	if SensitivityRank(spec.prop.EffectiveSensitivity()) > SensitivityRank(capOf()) {
		return false
	}
	return compare(c, valueText(a.Value))
}

func (e *Engine) textMatches(r *read, text string, row graph.ObjectRow, cap model.Sensitivity) bool {
	if strings.Contains(strings.ToLower(row.Name), text) {
		return true
	}
	info := e.types.byNo[row.TypeNo]
	for no, a := range row.Attrs {
		s, isText := a.Value.(string)
		prop, known := info.byAttr[no]
		if !known || !isText || prop.IsDeprecated() || !r.designed(a.Basis) || SensitivityRank(prop.EffectiveSensitivity()) > SensitivityRank(cap) {
			continue
		}
		if strings.Contains(strings.ToLower(s), text) {
			return true
		}
	}
	return false
}
