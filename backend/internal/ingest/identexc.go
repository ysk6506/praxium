package ingest

import (
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The decisions of people about pairs of objects (ADR-0242 decision 3) reach the identification as pairs of keys: a pair that was decided to be two things never lets a
// record hold a key of each. A pair that was decided to be one thing is merged by the apply of the decision, not here (ADR-0265).

// IdentityException is a pair of identifier keys of one type, by the signature the identification keeps keys by, that are of two things: no record may hold both.
type IdentityException struct {
	// TypeNo is the number of the object type of the keys.
	TypeNo int
	// A and B are the signatures of the two keys (ExceptionKeyHash).
	A, B KeyHash
}

// ExceptionKeyHash is the signature of a key a decision of people keeps of an object: the name of the key the model's table of the same things has (an identifier scheme, or
// properties joined by "+") and its tidied value (the values of the parts joined by the separator of the model, model.JoinKeyValue). A key that is no scheme and whose name and
// value do not fit part to part gives false: the identification does not find it by its name.
func ExceptionKeyHash(name, value string) (KeyHash, bool) {
	var parts []graph.KeyPart
	switch {
	case strings.HasPrefix(name, "is."):
		parts = []graph.KeyPart{{Kind: graph.PartScheme, Ref: name, Value: value}}
	case strings.HasPrefix(name, "pr."):
		refs, vals := strings.Split(name, "+"), strings.Split(value, model.KeyValueSeparator)
		if len(refs) != len(vals) {
			return KeyHash{}, false
		}
		for i, ref := range refs {
			if !strings.HasPrefix(ref, "pr.") {
				return KeyHash{}, false
			}
			parts = append(parts, graph.KeyPart{Kind: graph.PartProperty, Ref: ref, Value: vals[i]})
		}
	default:
		return KeyHash{}, false
	}
	_, h, err := keySignature(parts)
	return h, err == nil
}

// WithExceptions gives the bundle the decisions of people the identification reads (IdentifyStart.Exceptions). It gives the bundle.
func (b *PlanBundle) WithExceptions(rows []IdentityException) *PlanBundle {
	b.exceptions = rows
	return b
}
