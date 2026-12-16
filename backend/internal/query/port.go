package query

import (
	"encoding/base64"
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The parts of the built-in reads that the reader over the query executor (adapter.kgsql) and the use case of reading (core.kgread) share:
// the cursor, the fingerprint of a question, the input and the answer of the read of the reachable set, and the ids of a version that is not
// there. The reads themselves are made by the reader (ADR-0198).

// Cursor is the opaque continuation of a paged answer. It holds the generation of the KG it was issued in (a cursor of another generation is
// refused), the fingerprint of the question it belongs to, and the place after which the next page starts: an object id (find) or a step and
// the key of a link (neighbors). It holds no change number: a page is read as of the head, or as of the change number the question pins
// (ADR-0198, REQ-590).
type Cursor struct {
	Gen   int64  `json:"g"`
	Query string `json:"q"`
	Step  int    `json:"t,omitempty"`
	After string `json:"k"`
	// Vals are the values of the sort keys of the last item of the page (a text, or null for an item that has none); there are none for the default order.
	Vals []*string `json:"o,omitempty"`
}

// Encode writes the cursor as the opaque text an answer gives.
func (c Cursor) Encode() string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeCursor reads a cursor of the question with the fingerprint query; a cursor of another question or one that is not a cursor is refused with
// CodeCursorInvalid.
func DecodeCursor(text, query string) (Cursor, error) {
	var c Cursor
	raw, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || json.Unmarshal(raw, &c) != nil || c.After == "" {
		return c, kernel.Errorf(CodeCursorInvalid, "the cursor is not one this query issued")
	}
	if c.Query != query {
		return c, kernel.Errorf(CodeCursorInvalid, "the cursor belongs to another query")
	}
	return c, nil
}

// Fingerprint identifies a question apart from its page: two requests with the same fingerprint ask the same thing.
func Fingerprint(name string, parts ...any) string { return fingerprint(name, parts...) }

// InputError is an input that breaks a rule, naming the field of the request it is about.
func InputError(field, format string, args ...any) error { return inputf(field, format, args...) }

// VersionMissing is the error of a KG version that does not exist in the KG.
func VersionMissing(id string) error {
	return &versionMissing{id: id, err: kernel.Errorf(CodeVersionNotFound, "no version %q in the KG", id)}
}

// ReachInput is the input of the read of the reachable set: the objects that can be reached from one object along links of the named types.
type ReachInput struct {
	Common
	ObjectID  string
	LinkTypes []string
	// Direction is out, in or both; empty means out.
	Direction string
	// MaxDepth and MaxNodes are the depth the search ends at and the number of objects it may visit; zero means the defaults of the graph function.
	MaxDepth, MaxNodes int
}

// ReachItem is one object that was reached, with how many links away it is.
type ReachItem struct {
	ObjectID    string `json:"object_id"`
	ObjectType  string `json:"object_type"`
	DisplayName string `json:"display_name"`
	Depth       int    `json:"depth"`
}

// ReachData is the body of the answer of the read of the reachable set: the objects, nearest first. Whether the answer was cut is in the envelope.
type ReachData struct {
	Object ObjectRef   `json:"object"`
	Items  []ReachItem `json:"items"`
	// ResolvedFrom is the id that was asked when it is the old id of an object that was merged into the one answered (get has the same field).
	ResolvedFrom string `json:"resolved_from,omitempty"`
}
