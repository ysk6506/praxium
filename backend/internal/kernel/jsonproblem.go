package kernel

import (
	"encoding/json"
	"errors"
	"strings"
)

// DecodeProblem says where a strict decode of a JSON document failed and why, in the words a screen can lay on a field (REQ-1272): the JSON
// pointer (RFC 6901) of the place, a short reason (unknown_field, type, syntax or invalid) and the values the sentence is made of. A decoder
// that refuses an unknown field does not say where the field was, so the pointer of that reason is the document ("").
func DecodeProblem(err error) (pointer, reason string, params map[string]any) {
	params = map[string]any{}
	var typed *json.UnmarshalTypeError
	var syntax *json.SyntaxError
	switch {
	case errors.As(err, &typed):
		if typed.Field != "" {
			pointer = "/" + strings.ReplaceAll(typed.Field, ".", "/")
		}
		params["expected"], params["got"] = typed.Type.String(), typed.Value
		return pointer, "type", params
	case errors.As(err, &syntax):
		params["offset"] = syntax.Offset
		return "", "syntax", params
	}
	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		params["field"] = strings.Trim(name, `"`)
		return "", "unknown_field", params
	}
	return "", "invalid", params
}
