package contract

import "strings"

// ErrorAnswer is the body of every error of the API, whichever door it comes by (the routes, the MCP entrance, the webhooks): one object, error (ADR-0253
// decision 2). Message says what happened and Fix what to do next, both made from the catalogue and the params; Errors lists the wrong fields of a 422; a 412
// carries CurrentETag and ChangedFields.
type ErrorAnswer struct {
	Error ErrorObject `json:"error"`
}

// ErrorObject is the error of an ErrorAnswer.
type ErrorObject struct {
	Code    string         `json:"code"`
	Status  int            `json:"status"`
	TraceID string         `json:"trace_id"`
	Message string         `json:"message"`
	Fix     string         `json:"fix"`
	Params  map[string]any `json:"params,omitempty"`
	// CurrentETag and ChangedFields are in a 412 and only there; ChangedFields is a list even when the server cannot say what changed (it is empty then).
	CurrentETag   string         `json:"current_etag,omitempty"`
	ChangedFields *[]string      `json:"changed_fields,omitempty"`
	Errors        []FieldProblem `json:"errors,omitempty"`
}

// FieldProblem is one wrong field of the input of a 422 (or of the check of a definition).
type FieldProblem struct {
	Pointer string         `json:"pointer"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Params  map[string]any `json:"params,omitempty"`
}

// NewErrorAnswer builds the error of a code of the catalogue. A code outside it is the caller's bug and is told as server.internal with no params. The
// 412 extras come from params (current_etag) and from changed, the pointers of the fields that changed since the version the caller read.
func NewErrorAnswer(code string, params map[string]any, trace string, fields []FieldProblem, changed []string) ErrorAnswer {
	entry, ok := LookupProblem(code)
	if !ok {
		entry, _ = LookupProblem("server.internal")
		params, fields, changed = nil, nil, nil
	}
	e := ErrorObject{Code: entry.Code, Status: entry.Status, TraceID: trace, Message: MessageOf(entry.Code, params), Fix: FixOf(entry.Code, params), Params: params, Errors: fields}
	for i := range e.Errors {
		if strings.TrimSpace(e.Errors[i].Message) == "" {
			e.Errors[i].Message = FieldMessage(e.Errors[i].Code, e.Errors[i].Params)
		}
	}
	if entry.Status == 412 {
		if tag, ok := params["current_etag"].(string); ok {
			e.CurrentETag = tag
		}
		if changed == nil {
			changed = []string{}
		}
		e.ChangedFields = &changed
	}
	return ErrorAnswer{Error: e}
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
