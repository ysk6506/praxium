package model

import (
	"encoding/json"
	"slices"
	"sort"
)

// The row scope (ADR-0204): what a caller may read of the objects of a KG when its grants name object conditions, the values of the scope keys
// of a type (kg-model.md 3.1). It is the one value that every reading of the rows is judged by: the executor hands it to the database as a setting
// and the views of the scoped schemas cut the rows by it, and the engine of the snapshots is given the same rules through the read filter.
// It is made of the model alone, so that the type numbers, the attribute numbers and the order of the slots are those of the query schema.

// MaxScopeSlots is the most scope keys a type has, own and inherited. A scope key is read by its slot: the place it has among the scope keys
// of the type, the properties in the order ScopeSlots gives.
const MaxScopeSlots = maxScopeKeys

// ScopeSlots are the attribute numbers of the scope keys of a type, in slot order: the order of the effective properties (those of the ancestors
// first). The query schema and the row scope both count the slots by this order, so a slot means one attribute in both.
func (r *Registry) ScopeSlots(id ObjectTypeID) []int {
	var out []int
	for _, pid := range r.ScopeKeys(id) {
		if ref, ok := r.Property(pid); ok {
			out = append(out, ref.Property.AttrNo)
		}
	}
	return out
}

// HasScopeKeys says whether some object type of the model has a scope key. Only then does a KG have the scoped schemas that a row scope is read in.
func (r *Registry) HasScopeKeys() bool {
	for _, t := range r.ObjectTypes() {
		if len(r.ScopeKeys(t.ID)) > 0 {
			return true
		}
	}
	return false
}

// ScopeSelector picks object types: Kind is "type" (the type and every type below it) or "layer" and Ref the name.
type ScopeSelector struct {
	Kind string
	Ref  string
}

// ScopeRule is what one grant lets its holder read: the types it covers (none means every type) and the conditions on the values of scope keys, by the
// name of the property, each with the values that are allowed. An object is covered when its type is one the selectors pick and, for every condition,
// the value of that scope key is one of the allowed values. A type that does not have the scope key of a condition is not covered.
type ScopeRule struct {
	Types      []ScopeSelector
	Conditions map[string][]string
}

// SlotRule is one rule as it holds for one type: for each slot the values that are allowed, or nil when the slot is not constrained.
type SlotRule [MaxScopeSlots][]string

// RowScope is the union of the rules a caller reads by, worked out for each type of the model. A type with no rule is not readable at all.
type RowScope struct {
	types map[int][]SlotRule
}

// NewRowScope works the rules out against the model. A rule that names a type or a scope key the model does not have covers nothing.
func NewRowScope(reg *Registry, rules []ScopeRule) *RowScope {
	rs := &RowScope{types: map[int][]SlotRule{}}
	for _, t := range reg.ObjectTypes() {
		names := slotNames(reg, t.ID)
		for _, rule := range rules {
			if !selects(reg, rule.Types, t) {
				continue
			}
			if sr, ok := slotRuleOf(rule.Conditions, names); ok {
				rs.types[t.TypeNo] = append(rs.types[t.TypeNo], sr)
			}
		}
		rs.types[t.TypeNo] = tidyRules(rs.types[t.TypeNo])
		if len(rs.types[t.TypeNo]) == 0 {
			delete(rs.types, t.TypeNo)
		}
	}
	return rs
}

func slotNames(reg *Registry, id ObjectTypeID) []string {
	var out []string
	for _, pid := range reg.ScopeKeys(id) {
		if ref, ok := reg.Property(pid); ok {
			out = append(out, ref.Property.Name)
		}
	}
	return out
}

func selects(reg *Registry, sels []ScopeSelector, t ObjectType) bool {
	if len(sels) == 0 {
		return true
	}
	for _, s := range sels {
		switch s.Kind {
		case "type":
			if root, ok := reg.ObjectTypeByName(s.Ref); ok && reg.IsSubtypeOf(t.ID, root.ID) {
				return true
			}
		case "layer":
			if string(t.Layer) == s.Ref {
				return true
			}
		}
	}
	return false
}

// slotRuleOf puts the conditions of a rule into the slots of a type; it is false when a condition names a scope key the type does not have or allows no value.
func slotRuleOf(conds map[string][]string, names []string) (SlotRule, bool) {
	var sr SlotRule
	for name, values := range conds {
		i := slices.Index(names, name)
		if i < 0 || i >= MaxScopeSlots || len(values) == 0 {
			return sr, false
		}
		sr[i] = sortedUnique(values)
	}
	return sr, true
}

func sortedUnique(values []string) []string {
	out := slices.Clone(values)
	sort.Strings(out)
	return slices.Compact(out)
}

// tidyRules drops the rules that another one repeats, and every other rule of a type that a rule without conditions covers whole.
func tidyRules(rules []SlotRule) []SlotRule {
	for _, r := range rules {
		if r.unconstrained() {
			return []SlotRule{{}}
		}
	}
	var out []SlotRule
	for _, r := range rules {
		if !slices.ContainsFunc(out, func(o SlotRule) bool { return slotRulesEqual(o, r) }) {
			out = append(out, r)
		}
	}
	return out
}

// unconstrained says that no slot of the rule has a condition: it covers every object of the type.
func (r SlotRule) unconstrained() bool {
	for _, v := range r {
		if v != nil {
			return false
		}
	}
	return true
}

func slotRulesEqual(a, b SlotRule) bool {
	for i := range a {
		if !slices.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

// Allows is the judgement of one object: its type and the values of its scope keys by slot (nil for a value the object does not have). It is the same
// judgement the views of the scoped schemas make in the database; the tests lock the two to each other.
func (s *RowScope) Allows(typeNo int, values []*string) bool {
	for _, r := range s.types[typeNo] {
		ok := true
		for i, allowed := range r {
			if allowed == nil {
				continue
			}
			if i >= len(values) || values[i] == nil || !slices.Contains(allowed, *values[i]) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// Covers says whether any object of the type can be read.
func (s *RowScope) Covers(typeNo int) bool { return len(s.types[typeNo]) > 0 }

// Whole says whether every object of the type can be read: a rule with no conditions covers it.
func (s *RowScope) Whole(typeNo int) bool {
	rules := s.types[typeNo]
	return len(rules) == 1 && rules[0].unconstrained()
}

// Setting is the text the executor puts in the setting of the transaction (praxium.row_scope): {"r": [rule, ...]} where a rule is {"t": [type numbers], "v":
// [four lists of allowed values or null]}. Types whose rule is the same are in one rule, so the text is as long as the values the grants name and does not grow
// with the number of types: the database parses it for every row it judges. "{}" when nothing is readable.
func (s *RowScope) Setting() string {
	type rule struct {
		T []int                   `json:"t"`
		V [MaxScopeSlots][]string `json:"v"`
	}
	var list []*rule
	byKey := map[string]*rule{}
	nos := make([]int, 0, len(s.types))
	for no := range s.types {
		nos = append(nos, no)
	}
	sort.Ints(nos)
	for _, no := range nos {
		for _, r := range s.types[no] {
			key, _ := json.Marshal(r)
			if x, ok := byKey[string(key)]; ok {
				x.T = append(x.T, no)
				continue
			}
			x := &rule{T: []int{no}, V: r}
			byKey[string(key)] = x
			list = append(list, x)
		}
	}
	if len(list) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(map[string]any{"r": list})
	if err != nil {
		return "{}"
	}
	return string(raw)
}
