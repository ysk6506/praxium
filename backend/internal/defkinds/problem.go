// Package defkinds is the one place that knows the kinds of definition an item of the definition store may be of (REQ-1270): for each kind its
// name, the Go type its document is read into, the schema of that document in the contract (made from the type, so a field that is added to the
// type is added to the contract or a test fails), the check of a document that needs no database, and the codes of its problems. The routes
// that a screen builds a form from (the schemas of the contract, GET /v1/catalog/definition-kinds, the :validate routes) and the check of a merge
// all take their words from here.
package defkinds

import (
	"bytes"
	"encoding/json"
	"io"
)

// Problem is one thing wrong in the document of an item: where in the document (a JSON pointer, RFC 6901), the stable code, the values its
// sentence is made of and the sentence in English.
type Problem struct {
	Pointer string
	Code    string
	Params  map[string]any
	Message string
}

// strictDecode reads one JSON object into v and refuses a field it does not know and text after the value; what is wrong is a problem of the
// code family the kind has (family+".body.invalid", ".field.unknown", ".field.type").
func strictDecode(family string, body []byte, v any) *Problem {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return decodeProblem(family, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return &Problem{Code: family + ".body.invalid", Params: map[string]any{}, Message: "the body has text after the JSON value"}
	}
	return nil
}
