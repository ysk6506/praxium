package model

import (
	"fmt"
	"strings"
)

// The values a key has on an object, as the judgement of two objects reads them and as a merge keeps them of the object it takes in (ADR-0266 decision 10).

// Placeholders are the values that never identify anything, in lower case: the empty one and what any identifier scheme lists as a blank a maker left.
func (r *Registry) Placeholders() []string {
	seen, out := map[string]bool{"": true}, []string{""}
	for _, s := range r.IdentifierSchemes() {
		for _, v := range s.PlaceholderValues {
			if v = strings.ToLower(v); !seen[v] {
				seen[v], out = true, append(out, v)
			}
		}
	}
	return out
}

// PropertyKeyValues are the texts a stored value of a property gives a key, each in the normal form of the value type.
func PropertyKeyValues(value any, t ValueTypeID) []string {
	var raw []string
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		raw = []string{v}
	case []any:
		for _, e := range v {
			if s, ok := e.(string); ok {
				raw = append(raw, s)
			}
		}
	default:
		raw = []string{fmt.Sprint(v)}
	}
	for i, s := range raw {
		if n, err := NormalizeValue(t, s); err == nil {
			raw[i] = n
		}
	}
	return raw
}

// JoinKeyColumns makes the composite values of the parts of a key: the product of what each part has, each joined with JoinKeyValue.
func JoinKeyColumns(cols [][]string) []string {
	var out []string
	for i, col := range cols {
		if i == 0 {
			out = col
			continue
		}
		next := make([]string, 0, len(out)*len(col))
		for _, head := range out {
			for _, v := range col {
				next = append(next, JoinKeyValue(head, v))
			}
		}
		out = next
	}
	return out
}
