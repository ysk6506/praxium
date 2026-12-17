package httpapi

import (
	"net/http"

	"github.com/ysk6506/praxium/backend/internal/contract"
)

// problemMediaType is the media type of every error: the error body keeps the name it always had; its body is the one error body of ADR-0253 decision 2.
const problemMediaType = "application/problem+json"

// fieldError is one entry of errors in an error body: which field is wrong, why, and in words.
type fieldError = contract.FieldProblem

// ProblemType is the address of the explanation of a code of the catalogue.
func ProblemType(code string) string { return "/v1/problems/" + code }

// problemWitness is told of every problem the server sends. Production leaves it nil; the tests of this package set it to hold every problem to the params
// the catalogue lists for its code (ADR-0225), so that a key that is not in the contract fails a test and not a screen.
var problemWitness func(code string, params map[string]any, errs []fieldError)

// fail answers with the error of a catalogue code. A code outside the catalogue is a bug of the server and is answered as server.internal.
func (c *call) fail(code string, params map[string]any, errs ...fieldError) {
	c.failWith(code, params, nil, errs)
}

// failWith is fail for a 412 that also says which fields changed since the version the caller read (nil when the server cannot tell).
func (c *call) failWith(code string, params map[string]any, changed []string, errs []fieldError) {
	entry, ok := contract.LookupProblem(code)
	if !ok {
		c.s.log.Error("a handler used a code outside the catalogue", "code", code, "trace_id", c.trace)
		entry, _ = contract.LookupProblem("server.internal")
		params, errs, changed = nil, nil, nil
	}
	if entry.Status == http.StatusUnauthorized {
		c.w.Header().Set("WWW-Authenticate", "Bearer")
	}
	if problemWitness != nil {
		problemWitness(entry.Code, params, errs)
	}
	c.writeJSON(entry.Status, problemMediaType, contract.NewErrorAnswer(entry.Code, params, c.trace, errs, changed))
}

// notFound is the answer for a missing or invisible resource (both look alike). id is what the request asked for
// (a name, an id, a path); it is in the params so the caller can say what was not found, and it is left out when
// the request named nothing.
func (c *call) notFound(resource, id string) {
	params := map[string]any{"resource": resource}
	if id != "" {
		params["id"] = id
	}
	c.fail("not_found.resource", params)
}

// field is the problem entry of one wrong field of a body.
func field(pointer, code string, params map[string]any) fieldError {
	return fieldError{Pointer: pointer, Code: code, Params: params}
}
