package contract

import "strings"

// ErrorAnswer is the body of every error of the API, whichever door it comes by (the routes, the MCP entrance, the webhooks): a problem document of
// RFC 9457 with its members at the top level (type, title, status, detail, instance) and the extension members every error carries (ADR-0253 decision 2).
// Detail says what happened and Fix what to do next, both made from the catalogue and the params; Errors lists the wrong fields of a 422; a 412 may carry
// CurrentETag, and ChangedFields when the server knows what changed.
type ErrorAnswer struct {
	Type     string         `json:"type"`
	Title    string         `json:"title"`
	Status   int            `json:"status"`
	Detail   string         `json:"detail"`
	Instance string         `json:"instance,omitempty"`
	Code     string         `json:"code"`
	Fix      string         `json:"fix"`
	Params   map[string]any `json:"params,omitempty"`
	TraceID  string         `json:"trace_id"`
	Errors   []FieldProblem `json:"errors,omitempty"`
	// CurrentETag and ChangedFields are in a 412 and only there. ChangedFields is left out when the server cannot say what changed: an empty list would
	// say that nothing changed.
	CurrentETag   string    `json:"current_etag,omitempty"`
	ChangedFields *[]string `json:"changed_fields,omitempty"`
}

// problemTitles are the short English titles of the groups of the catalogue, for logs and for generic clients of problem documents.
var problemTitles = map[string]string{
	"auth": "Unauthorized", "permission": "Forbidden", "not_found": "Not found", "invalid_input": "Invalid input", "conflict": "Conflict",
	"rate_limited": "Too many requests", "blocked": "Blocked", "stale": "Stale", "server": "Server error",
}

// ProblemType is the address of the explanation of a code of the catalogue.
func ProblemType(code string) string { return "/v1/problems/" + code }

// FieldProblem is one wrong field of the input of a 422 (or of the check of a definition).
type FieldProblem struct {
	Pointer string         `json:"pointer"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Params  map[string]any `json:"params,omitempty"`
}

// NewErrorAnswer builds the error of a code of the catalogue. A code outside it is the caller's bug and is told as server.internal with no params. The
// 412 extras come from params (current_etag) and from changed, the pointers of the fields that changed since the version the caller read: nil says the
// server cannot tell, and changed_fields is then left out.
func NewErrorAnswer(code string, params map[string]any, trace string, fields []FieldProblem, changed []string) ErrorAnswer {
	entry, ok := LookupProblem(code)
	if !ok {
		entry, _ = LookupProblem("server.internal")
		params, fields, changed = nil, nil, nil
	}
	e := ErrorAnswer{Type: ProblemType(entry.Code), Title: problemTitles[entry.Group], Status: entry.Status, Detail: MessageOf(entry.Code, params), Code: entry.Code,
		Fix: FixOf(entry.Code, params), Params: params, TraceID: trace, Errors: fields}
	for i := range e.Errors {
		if strings.TrimSpace(e.Errors[i].Message) == "" {
			e.Errors[i].Message = FieldMessage(e.Errors[i].Code, e.Errors[i].Params)
		}
	}
	if entry.Status == 412 {
		if tag, ok := params["current_etag"].(string); ok {
			e.CurrentETag = tag
		}
		if changed != nil {
			e.ChangedFields = &changed
		}
	}
	return e
}

// FieldMessage says in a sentence why a field is wrong, from the code of the field error and its params.
func FieldMessage(code string, params map[string]any) string {
	if m, ok := params["message"].(string); ok && strings.TrimSpace(m) != "" {
		return m
	}
	if m, ok := params["reason"].(string); ok && strings.TrimSpace(m) != "" {
		return m
	}
	switch code {
	case "invalid_input.field_required":
		return "This field is required."
	case "invalid_input.field_format":
		if want, ok := params["expected"].(string); ok && want != "" {
			return "The value has the wrong format; expected " + want + "."
		}
		return "The value has the wrong format."
	}
	if entry, ok := LookupProblem(code); ok {
		return MessageOf(entry.Code, params)
	}
	return "The value is not accepted (" + code + ")."
}
