package mcpapi

import (
	"encoding/json"
	"net/http"

	"github.com/ysk6506/praxium/backend/internal/contract"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

const (
	problemMediaType = "application/problem+json"
	jsonMediaType    = "application/json"
)

// answer is where an HTTP answer is written: the writer and the trace id of the call.
type answer struct {
	w     http.ResponseWriter
	trace string
	// path is the path of the request: it is the `instance` of a problem the entrance answers with (RFC 9457), as on the routes of the REST door.
	path string
}

// header sets the headers every answer of /mcp carries: JSON only, never cached, never sniffed.
func (a answer) header(media string) {
	h := a.w.Header()
	h.Set("Content-Type", media)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
}

func (a answer) json(status int, media string, body any) {
	data, err := json.Marshal(body)
	if err != nil {
		a.header(media)
		a.w.WriteHeader(http.StatusInternalServerError)
		_, _ = a.w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"Internal error."}}`))
		return
	}
	a.header(media)
	a.w.WriteHeader(status)
	_, _ = a.w.Write(append(data, '\n'))
}

// problem answers with a problem of the catalogue; a code outside it is a bug of the server and answers as one.
func (a answer) problem(code string, params map[string]any) {
	entry, ok := contract.LookupProblem(code)
	if !ok {
		entry, _ = contract.LookupProblem("server.internal")
		params = nil
	}
	if entry.Status == http.StatusUnauthorized {
		a.w.Header().Set("WWW-Authenticate", "Bearer")
	}
	body := contract.NewErrorAnswer(entry.Code, params, a.trace, nil, nil)
	body.Instance = a.path
	a.json(entry.Status, problemMediaType, body)
}

// kgProblem answers with the problem the gate or the use case gave.
func (a answer) kgProblem(p *kgread.Problem) {
	if p.RetryAfter > 0 {
		a.w.Header().Set("Retry-After", itoa(p.RetryAfter))
	}
	var fields []contract.FieldProblem
	for _, f := range p.Fields {
		fields = append(fields, contract.FieldProblem{Pointer: f.Pointer, Code: f.Code, Params: f.Params})
	}
	entry, ok := contract.LookupProblem(p.Code)
	if !ok {
		a.problem(p.Code, p.Params)
		return
	}
	if entry.Status == http.StatusUnauthorized {
		a.w.Header().Set("WWW-Authenticate", "Bearer")
	}
	body := contract.NewErrorAnswer(entry.Code, p.Params, a.trace, fields, nil)
	body.Instance = a.path
	a.json(entry.Status, problemMediaType, body)
}

// rpcError answers an HTTP error with a JSON-RPC error body. id is the id of the request, when it had one.
func (a answer) rpcError(status int, id json.RawMessage, e rpcError) {
	a.json(status, jsonMediaType, errMessage{JSONRPC: "2.0", ID: id, Error: &e})
}

// result answers 200 with the result of a request.
func (a answer) result(id json.RawMessage, result any) {
	a.json(http.StatusOK, jsonMediaType, okMessage{JSONRPC: "2.0", ID: id, Result: result})
}

// accepted answers 202 to a notification, with no body.
func (a answer) accepted() {
	a.header(jsonMediaType)
	a.w.Header().Del("Content-Type")
	a.w.WriteHeader(http.StatusAccepted)
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
