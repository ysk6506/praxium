package query

import (
	"math/big"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The sort of a list read (REQ-1304, ADR-0223): find and neighbors give their items in the order the caller asks for, by the fields of the item, and find also by an
// attribute of the objects it matches. The default order stays the one the reads always had (the object ids for find; the step, the link type and the ends for
// neighbors), and the ends of the links or the ids are the last keys, so that the order is complete and a cursor goes on after the last item of a page.

// The fields of an item of find that a sort may name besides the attributes of the objects.
const (
	SortObjectID    = "object_id"
	SortDisplayName = "display_name"
	SortObjectType  = "object_type"
)

// MaxSortKeys is how many keys a sort has at most.
const MaxSortKeys = 3

// SortKey is one key of a sort: the name of a field and whether it goes from the greatest.
type SortKey struct {
	Field string
	Desc  bool
}

// SortParts is what the fingerprint of a question keeps of its sort.
func SortParts(keys []SortKey) []any {
	out := []any{}
	for _, k := range keys {
		out = append(out, k.Field, k.Desc)
	}
	return out
}

// NamesPart is what the fingerprint of a question keeps of a list of names.
func NamesPart(names []string) []any {
	out := []any{}
	for _, n := range names {
		out = append(out, n)
	}
	return out
}

// SortClass is how the values of a key compare: as numbers or as text (the bytes of the text, as the collation C of the database does).
type SortClass int

// The two classes of a key.
const (
	SortText SortClass = iota
	SortNumber
)

// SortClassOf is the class of the values of a property of the kind, and false for a kind that has no order (a list or a map).
func SortClassOf(k model.BaseKind) (SortClass, bool) {
	switch k {
	case model.BaseInteger, model.BaseNumber, model.BaseQuantity:
		return SortNumber, true
	case model.BaseList, model.BaseMap:
		return SortText, false
	}
	return SortText, true
}

// CheckSortKeys refuses a sort that names a field twice or has more than MaxSortKeys keys.
func CheckSortKeys(keys []SortKey) error {
	if len(keys) > MaxSortKeys {
		return kernel.Errorf(CodeSortField, "a sort has at most %d keys, not %d", MaxSortKeys, len(keys))
	}
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k.Field] {
			return kernel.Errorf(CodeSortField, "the sort names %q twice", k.Field)
		}
		seen[k.Field] = true
	}
	return nil
}

// SortAttribute checks the attribute a sort of find names against the properties of that name that the types which may match have (kinds gives the kind of each):
// every type has it, it is not volatile or deprecated, the caller may read it whatever the object (its sensitivity is not above floor), and its values are of one
// class. A sort on what the caller may not read would tell the order of its values.
func SortAttribute(name string, props []model.Property, missing bool, kinds func(model.Property) model.BaseKind, floor model.Sensitivity) (SortClass, error) {
	if missing || len(props) == 0 {
		return SortText, kernel.Errorf(CodeSortField, "no attribute %q on every one of the chosen types; name the types (object_type) that have it, and the sort fields of an item are %s, %s and %s",
			name, SortObjectID, SortDisplayName, SortObjectType)
	}
	class, set := SortText, false
	for _, p := range props {
		switch {
		case p.EffectiveHistory() == model.HistoryVolatile:
			return SortText, kernel.Errorf(CodeSortField, "attribute %q is volatile; sorts on volatile attributes are not served", name)
		case p.IsDeprecated():
			return SortText, kernel.Errorf(CodeSortField, "attribute %q is deprecated: it is no longer sorted on", name)
		case SensitivityRank(p.EffectiveSensitivity()) > SensitivityRank(floor):
			return SortText, kernel.Errorf(CodeHiddenFilter, "attribute %q is above what the caller may read", name)
		}
		c, ordered := SortClassOf(kinds(p))
		if !ordered {
			return SortText, kernel.Errorf(CodeSortField, "attribute %q holds a list or a map, which has no order", name)
		}
		if set && c != class {
			return SortText, kernel.Errorf(CodeSortField, "attribute %q holds numbers on some of the chosen types and text on others", name)
		}
		class, set = c, true
	}
	return class, nil
}

// sortVal is the value of a key for one item: nothing, a number or a text.
type sortVal struct {
	null bool
	num  *big.Rat
	text string
}

func nullVal() sortVal         { return sortVal{null: true} }
func textVal(s string) sortVal { return sortVal{text: s} }
func numberVal(s string) sortVal {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(s))
	if !ok || s == "" {
		return nullVal()
	}
	return sortVal{num: r}
}

// cmp orders two values of one key, a value with nothing last whichever way the key goes.
func (v sortVal) cmp(o sortVal, desc bool) int {
	switch {
	case v.null && o.null:
		return 0
	case v.null:
		return 1
	case o.null:
		return -1
	}
	var c int
	if v.num != nil && o.num != nil {
		c = v.num.Cmp(o.num)
	} else {
		c = strings.Compare(v.text, o.text)
	}
	if desc {
		c = -c
	}
	return c
}

// cursorText is the value as a cursor keeps it: nil for nothing.
func (v sortVal) cursorText() *string {
	switch {
	case v.null:
		return nil
	case v.num != nil:
		s := v.num.RatString()
		return &s
	}
	s := v.text
	return &s
}

// valOfCursor reads a value a cursor kept, of the class of its key.
func valOfCursor(s *string, class SortClass) sortVal {
	switch {
	case s == nil:
		return nullVal()
	case class == SortNumber:
		return numberVal(*s)
	}
	return textVal(*s)
}

// CursorTexts are the values of the keys of the last item of a page, as a cursor keeps them.
type CursorTexts []*string

// IsBaseField says whether a name of `fields` is one of the four fields every item of find carries: it is accepted and adds nothing.
func IsBaseField(name string) bool {
	switch name {
	case "object_id", "object_type", "display_name", "matched_on":
		return true
	}
	return false
}
