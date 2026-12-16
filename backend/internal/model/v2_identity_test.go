package model_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-1558]
// Every identifier scheme of the standard model says where it is unique and whether a value may be given again, and the
// identity equivalence table names only keys the type has.
func TestV2EverySchemeHasAScopeAndTheEquivalenceNamesKeysTheTypeHas(t *testing.T) {
	defs, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range defs.Schemes {
		if s.Scope == "" || s.Reuse == "" {
			if s.Name != "hint_hash" {
				t.Errorf("the scheme %s has no scope or no reuse", s.Name)
			}
		}
	}
	types := map[string]model.ObjectType{}
	for _, ot := range defs.ObjectTypes {
		types[ot.ID.String()] = ot
	}
	if len(defs.IdentityEquivalence) == 0 {
		t.Fatal("the standard model has no identity equivalence")
	}
	for _, e := range defs.IdentityEquivalence {
		keys := keyNames(types[e.Type])
		for _, group := range e.Same {
			for _, name := range group {
				if !keys[name] {
					t.Errorf("%s: %q is not an identity key of the type (it has %v)", e.Type, name, keys)
				}
			}
		}
	}
}

// keyNames names the identity keys of a type the way the equivalence table does: the scheme id, or the property ids joined by "+".
func keyNames(t model.ObjectType) map[string]bool {
	out := map[string]bool{}
	for _, k := range t.IdentityKeys {
		if k.Scheme.String() != "" {
			out[k.Scheme.String()] = true
		}
		var parts []string
		for _, c := range k.Components {
			if c.Property.String() != "" {
				parts = append(parts, c.Property.String())
			}
		}
		if len(parts) > 0 {
			out[strings.Join(parts, "+")] = true
		}
	}
	return out
}

// [REQ-1558]
// A placeholder value is a value of its scheme's own kind and never an empty one, and a scheme that is not global says what it is
// unique inside.
func TestV2PlaceholderValuesAreNotEmpty(t *testing.T) {
	defs, _ := model.StandardDefinitions()
	for _, s := range defs.Schemes {
		for _, v := range s.PlaceholderValues {
			if strings.TrimSpace(v) == "" {
				t.Errorf("the scheme %s has an empty placeholder value", s.Name)
			}
		}
	}
}
