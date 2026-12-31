package ingest

import (
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The decisions of people about pairs of objects (ADR-0242 decision 3) reach the identification as edges between two keys: a pair that was decided to be one thing
// joins a key of each of the two objects, as two keys of one row do, and a pair that was decided to be two things never lets a record hold a key of each. A KG that
// is built again from the sources thus makes the same objects as the one the people decided on. The apply of a run records the merge an edge stands for (graph.KeyJoin),
// so that a decision of different can take it back (ADR-0265).

// IdentityException is one edge: two identifier keys of one type, by the signature the identification keeps keys by.
type IdentityException struct {
	// TypeNo is the number of the object type of the keys.
	TypeNo int
	// A and B are the signatures of the two keys (ExceptionKeyHash), A of the object that stays when the pair is one thing.
	A, B KeyHash
	// Same says that the two keys are one thing (an edge); false says they are two (no record may hold both).
	Same bool
	// Prefer are the keys of the object that stays when the pair is one thing (its keys, by ExceptionKeyHash): the object a group of both is made as is the one of a
	// record of these keys, so that a KG made again keeps the id of the survivor. It is empty when no survivor was named.
	Prefer []KeyHash
	// TypeID and Pair are of a pair that is one thing: the id of the type and the ids of the two objects, the one that stays first.
	TypeID string
	Pair   [2]string
	// Sides are the two objects of a row of the decisions, with what finds where each stands (ADR-0266 decision 4): its keys and its representative records. Every edge
	// of a row carries them; an edge without sides is read as a row of the two keys alone. A row with records and no two keys is one edge whose A and B are zero.
	Sides []ExceptionSide
	// Survivor is the object of Sides that stays when the two are one ("" names none).
	Survivor string
}

// ExceptionSide is one object of a decision as the row keeps it.
type ExceptionSide struct {
	Object  string
	Keys    []KeyHash
	Records []ExceptionRecord
}

// ExceptionRecord names a representative record: the feed it is read by and the hash of its source, dataset and original key, the same in every KG.
type ExceptionRecord struct {
	Feed string
	Hash [16]byte
}

// keyJoins are the decisions of same as the apply of a run reads them.
func (b *PlanBundle) keyJoins() []graph.KeyJoin {
	if b == nil {
		return nil
	}
	var out []graph.KeyJoin
	for _, x := range b.exceptions {
		if x.Same {
			out = append(out, graph.KeyJoin{TypeID: x.TypeID, TypeNo: x.TypeNo, A: x.A, B: x.B, Pair: x.Pair})
		}
	}
	return out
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
