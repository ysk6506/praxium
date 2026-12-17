package contract

import (
	"regexp"
	"strings"
	"unicode"
)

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
	params = withMissing(entry.Code, params)
	fix := FixOf(entry.Code, params)
	if own, ok := params["fix"].(string); ok && strings.TrimSpace(own) != "" {
		fix = own // a refusal that knows the next step better than the catalogue says it (an id in an old format): it rides as the fix, not as a param
		rest := make(map[string]any, len(params))
		for k, v := range params {
			if k != "fix" {
				rest[k] = v
			}
		}
		params = rest
	}
	e := ErrorAnswer{Type: ProblemType(entry.Code), Title: problemTitles[entry.Group], Status: entry.Status, Detail: MessageOf(entry.Code, params), Code: entry.Code,
		Fix: fix, Params: params, TraceID: trace, Errors: fields}
	for i := range e.Errors {
		if m := strings.TrimSpace(e.Errors[i].Message); m == "" || isBareToken(m) {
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
	if m, ok := params["message"].(string); ok && strings.TrimSpace(m) != "" && !isBareToken(m) {
		return asSentence(m)
	}
	if m, ok := params["reason"].(string); ok && strings.TrimSpace(m) != "" {
		return reasonSentence(m)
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

// withMissing gives every 403 the params member `missing` (ADR-0253 decision 2): what the caller lacks to do what it asked, as words it can act on. For a refusal for a
// role they are the roles of `required` the caller does not hold (any one of them would do); for the other refusals they name the access that is lacking. A refusal that
// carries `missing` already keeps it. The params of the call are not changed.
func withMissing(code string, params map[string]any) map[string]any {
	if !strings.HasPrefix(code, "permission.") {
		return params
	}
	if _, ok := params["missing"]; ok {
		return params
	}
	out := make(map[string]any, len(params)+1)
	for k, v := range params {
		out[k] = v
	}
	out["missing"] = missingOf(code, params)
	return out
}

func missingOf(code string, params map[string]any) []string {
	switch code {
	case "permission.role_missing":
		held := map[string]bool{}
		for _, r := range wordsOf(params["held_roles"]) {
			held[r] = true
		}
		missing := []string{}
		for _, r := range wordsOf(params["required"]) {
			if !held[r] {
				missing = append(missing, r)
			}
		}
		if len(missing) == 0 {
			missing = append(missing, "role")
		}
		return missing
	case "permission.not_in_scope":
		if reason, ok := params["reason"].(string); ok && reason != "" {
			return []string{reason}
		}
		return []string{"scope"}
	case "permission.self_approval":
		return []string{"approval_by_another_person"}
	case "permission.hidden_attribute":
		return []string{"attribute_read"}
	}
	return []string{"viewer_role_only"}
}

// wordsOf reads a list of words from a params value, whether it was made as []string or came through JSON as []any.
func wordsOf(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// bareToken is a code as the server writes it inside: lower case words joined by underscores or dots, no space. It is never what a person is shown as the reason of a field.
var bareToken = regexp.MustCompile(`^[a-z][a-z0-9_.]*$`)

func isBareToken(s string) bool { return bareToken.MatchString(s) }

// reasonSentences say in a sentence the short reasons a decoder and the checks of the use cases give for a field.
var reasonSentences = map[string]string{
	"unknown_field": "This field is not accepted here; check its name or remove it.",
	"type":          "The value has the wrong type for this field.",
	"syntax":        "The JSON of the body is not valid.",
	"invalid":       "The value is not valid for this field.",
}

// reasonSentence is the reason as a sentence: a sentence stays as it is, a short reason is said in words, and a code the table does not know is said with its
// words apart, so that no answer gives a bare code as the message of a field.
func reasonSentence(reason string) string {
	if !isBareToken(reason) {
		return asSentence(reason)
	}
	if m, ok := reasonSentences[reason]; ok {
		return m
	}
	return "The value is not accepted: " + strings.ReplaceAll(strings.ReplaceAll(reason, "_", " "), ".", " ") + "."
}

// asSentence makes a reason written as a phrase into a sentence: the first letter is a capital and the last character is a full stop, a question mark or the like.
func asSentence(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return text
	}
	if first := []rune(text)[0]; unicode.IsLower(first) {
		text = string(unicode.ToUpper(first)) + string([]rune(text)[1:])
	}
	if last := text[len(text)-1]; !strings.ContainsRune(".!?", rune(last)) {
		text += "."
	}
	return text
}
