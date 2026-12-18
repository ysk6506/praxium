package pgstore

import (
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Entities as the change records name them in their numbers (pgschema.EntityKindObject and EntityKindLink) and as
// the port names them in a ChangeEntry.
const (
	entityNameObject = "object"
	entityNameLink   = "link"
)

// gradeNo is the number a grade has in the tables (graph.GradeNo, one meaning for both paths).
func gradeNo(g model.Grade) (int16, error) { return graph.GradeNo(g) }

// gradeOf is the grade of a number in the tables.
func gradeOf(n int16) (model.Grade, error) {
	list := model.Grades()
	if n < 0 || int(n) >= len(list) {
		return "", kernel.Errorf(kernel.CodeInternal, "a stored grade has the number %d", n)
	}
	return list[n], nil
}

// keyJSON is first_key of a new object; no key is null (graph.EncodeKey, one meaning for both paths).
func keyJSON(key []graph.KeyPart) (any, error) { return graph.EncodeKey(key) }

// keySignature is what the identification index (object_key) keeps of a key: the context object that the key
// hangs from (its first component, when it is a context; the object is found by ref and its number is ctx_no,
// 0 when there is none), the hash of the shape of the key and the values of the components that are not a
// context (16 bytes, the same rule as the ids; with the ids of the parents of the contexts after the first mixed
// in, ADR-0262), and the text the hash was made from. A key made of a set
// has no place in the index. A key that has no parts has none either.
func keySignature(key []graph.KeyPart) (ctx string, hash []byte, sig string, ok bool, err error) {
	if len(key) == 0 {
		return "", nil, "", false, nil
	}
	shape := make([]any, 0, len(key))
	values := make([]any, 0, len(key))
	var later []string
	for _, p := range key {
		switch p.Kind {
		case graph.PartSet:
			return "", nil, "", false, nil
		case graph.PartContext:
			if len(p.Objects) != 1 {
				return "", nil, "", false, nil
			}
			if ctx == "" {
				ctx = p.Objects[0].String()
			} else {
				later = append(later, p.Objects[0].String())
			}
			shape = append(shape, []any{string(p.Kind), p.Ref})
		default:
			shape = append(shape, []any{string(p.Kind), p.Ref})
			values = append(values, p.Value)
		}
	}
	sum, err := kernel.ContentHash([]any{"praxium.objectkey.v1", shape, values})
	if err != nil {
		return "", nil, "", false, err
	}
	text, err := marshal([]any{shape, values})
	return ctx, graph.MixKeySignature(sum[:graph.KeySignatureSize], later), string(text), true, err
}
