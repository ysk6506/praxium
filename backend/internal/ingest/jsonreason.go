package ingest

import (
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

// ReasonInvalidJSON is the reason of a line of JSON lines that is not one JSON value (and, for a file that reads an object, not an object).
const ReasonInvalidJSON = "invalid_json"

// jsonFailure says in a phrase why a line is not the JSON it must be, with the place in the line when the decoder gives one (a byte, counted from 1, of the
// line without its end). It holds none of the text of the line: a source's values never go into the words of a report (ADR-0129). err is what decoding the
// first value gave (nil when it went through and something follows it), dec the decoder that read the line and length the bytes of the line.
func jsonFailure(err error, dec *json.Decoder, length int) string {
	var syntax *json.SyntaxError
	var kind *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax):
		return "the line is not valid JSON, at byte " + strconv.FormatInt(max(syntax.Offset, 1), 10)
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "the JSON on the line ends before it is complete, at byte " + strconv.Itoa(length)
	case errors.As(err, &kind):
		return "the line is JSON, but a record is an object, not " + jsonKind(kind.Value)
	case err == nil && dec != nil:
		return "more than one JSON value is on the line, the second after byte " + strconv.FormatInt(dec.InputOffset(), 10)
	}
	return "the line is not valid JSON"
}

// jsonKind is the kind of value the decoder met where an object was needed.
func jsonKind(value string) string {
	switch value {
	case "array":
		return "an array"
	case "number", "string":
		return "a " + value
	case "bool":
		return "a boolean"
	}
	return "another kind of value"
}
