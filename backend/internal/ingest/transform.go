package ingest

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The value transforms of ADR-0239: a short, fixed list of operations a column applies to the text it read, one after the other.
// There is no condition, no arithmetic, no variable and no operation that takes more than one value; a need is met by adding one
// operation to this list by an ADR. Every operation takes a text and gives a text, or no value (which is not an error: a key column
// that has no value makes the line unreadable as it does now).

// The operations.
const (
	OpTrim        = "trim"
	OpLower       = "lower"
	OpUpper       = "upper"
	OpLastSegment = "last_segment"
	OpPrefix      = "prefix"
	OpSuffix      = "suffix"
	OpMatch       = "match"
	OpMap         = "map"
	OpEpochSecs   = "epoch_seconds"
	OpEpochMillis = "epoch_millis"
)

// The limits of the transforms.
const (
	MaxTransformSteps  = 3
	MaxTransformInput  = 4 << 10
	MaxTransformPatLen = 256
	MaxTransformTable  = 64
	maxTransformText   = 256
)

// TransformOps is the list of the operations, in the order of the ADR.
func TransformOps() []string {
	return []string{OpTrim, OpLower, OpUpper, OpLastSegment, OpPrefix, OpSuffix, OpMatch, OpMap, OpEpochSecs, OpEpochMillis}
}

func opsWithoutArgs() []string {
	return []string{OpTrim, OpLower, OpUpper, OpLastSegment, OpEpochSecs, OpEpochMillis}
}

// TransformStep is one operation of a transform. A step with no argument is written as its name alone.
type TransformStep struct {
	// Op is the operation (trim, lower, upper, last_segment, prefix, suffix, match, map, epoch_seconds, epoch_millis).
	Op string `json:"op"`
	// Text is what prefix and suffix put on the value.
	Text string `json:"text,omitempty"`
	// Pattern is the regular expression (RE2) of match; its first group is the value, or the whole match where it has no group.
	Pattern string `json:"pattern,omitempty"`
	// Table is what map turns a value into: at most 64 entries.
	Table map[string]string `json:"table,omitempty"`
	// Default is what map gives a value the table does not have; without it there is no value.
	Default *string `json:"default,omitempty"`
}

// ShorthandOps are the operations that may be written as a text (the operations that take no argument). The schema of the
// definition reads it.
func (TransformStep) ShorthandOps() []string { return opsWithoutArgs() }

// UnmarshalJSON reads a step that is a text (an operation with no argument) or an object.
func (s *TransformStep) UnmarshalJSON(b []byte) error {
	var name string
	if err := json.Unmarshal(b, &name); err == nil {
		*s = TransformStep{Op: name}
		return nil
	}
	type plain TransformStep
	var p plain
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return err
	}
	*s = TransformStep(p)
	return nil
}

// MarshalJSON writes a step that has no argument as its name.
func (s TransformStep) MarshalJSON() ([]byte, error) {
	if s.Text == "" && s.Pattern == "" && s.Table == nil && s.Default == nil && slices.Contains(opsWithoutArgs(), s.Op) {
		return json.Marshal(s.Op)
	}
	type plain TransformStep
	return json.Marshal(plain(s))
}

// opArgs says which arguments an operation takes.
type opArgs struct{ text, pattern, table, def bool }

var opSpecs = map[string]opArgs{
	OpTrim: {}, OpLower: {}, OpUpper: {}, OpLastSegment: {}, OpEpochSecs: {}, OpEpochMillis: {},
	OpPrefix: {text: true}, OpSuffix: {text: true}, OpMatch: {pattern: true}, OpMap: {table: true, def: true},
}

// problem says why the step cannot be used, or "".
func (s TransformStep) problem() string {
	spec, known := opSpecs[s.Op]
	switch {
	case s.Op == "":
		return "a step has no operation"
	case !known:
		return fmt.Sprintf("the operation %q is not one of: %s", clip(s.Op, idClipAt), strings.Join(TransformOps(), ", "))
	}
	for _, a := range []struct {
		given bool
		taken bool
		name  string
	}{{s.Text != "", spec.text, "text"}, {s.Pattern != "", spec.pattern, "pattern"}, {s.Table != nil, spec.table, "table"}, {s.Default != nil, spec.def, "default"}} {
		if a.given && !a.taken {
			return "the operation " + s.Op + " takes no " + a.name
		}
	}
	switch s.Op {
	case OpPrefix, OpSuffix:
		if s.Text == "" || len(s.Text) > maxTransformText || !utf8.ValidString(s.Text) {
			return "the operation " + s.Op + " needs a text of 1 to 256 bytes"
		}
	case OpMatch:
		return s.patternProblem()
	case OpMap:
		return s.tableProblem()
	}
	return ""
}

func (s TransformStep) patternProblem() string {
	if s.Pattern == "" || len(s.Pattern) > MaxTransformPatLen {
		return "the operation match needs a pattern of 1 to 256 bytes"
	}
	if _, err := regexp.Compile(s.Pattern); err != nil {
		return "the pattern of match is not a regular expression (RE2): " + clip(err.Error(), 120)
	}
	return ""
}

func (s TransformStep) tableProblem() string {
	if len(s.Table) == 0 || len(s.Table) > MaxTransformTable {
		return "the table of map needs 1 to 64 entries"
	}
	for k, v := range s.Table {
		if len(k) > maxTransformText || len(v) > maxTransformText {
			return "an entry of the table of map is longer than 256 bytes"
		}
	}
	if s.Default != nil && len(*s.Default) > maxTransformText {
		return "the default of map is longer than 256 bytes"
	}
	return ""
}

// transformProblem says why the transform of a column cannot be used (with the place of the step), or "".
func transformProblem(steps []TransformStep) (index int, reason string) {
	if len(steps) > MaxTransformSteps {
		return MaxTransformSteps, fmt.Sprintf("a transform has at most %d steps", MaxTransformSteps)
	}
	for i, s := range steps {
		if p := s.problem(); p != "" {
			return i, p
		}
	}
	return 0, ""
}

// compiledTransform is a transform that has been checked and whose patterns were compiled once.
type compiledTransform []compiledStep

type compiledStep struct {
	TransformStep
	re *regexp.Regexp
}

func compileTransform(steps []TransformStep) (compiledTransform, error) {
	if i, reason := transformProblem(steps); reason != "" {
		return nil, fmt.Errorf("step %d: %s", i+1, reason)
	}
	out := make(compiledTransform, len(steps))
	for i, s := range steps {
		out[i] = compiledStep{TransformStep: s}
		if s.Op == OpMatch {
			out[i].re = regexp.MustCompile(s.Pattern)
		}
	}
	return out, nil
}

// apply runs the steps on a text; false means there is no value.
func (t compiledTransform) apply(v string) (string, bool) {
	for _, s := range t {
		var ok bool
		if v, ok = s.apply(v); !ok {
			return "", false
		}
	}
	return v, true
}

func (s compiledStep) apply(v string) (string, bool) {
	switch s.Op {
	case OpTrim:
		return strings.TrimSpace(v), true
	case OpLower:
		return strings.ToLower(v), true
	case OpUpper:
		return strings.ToUpper(v), true
	case OpLastSegment:
		return lastSegment(v)
	case OpPrefix:
		return s.Text + v, true
	case OpSuffix:
		return v + s.Text, true
	case OpMatch:
		return s.match(v)
	case OpMap:
		return s.mapTo(v)
	}
	return epoch(s.Op, v)
}

func (s compiledStep) match(v string) (string, bool) {
	if len(v) > MaxTransformInput {
		return "", false
	}
	m := s.re.FindStringSubmatch(v)
	switch {
	case m == nil:
		return "", false
	case len(m) > 1:
		return m[1], m[1] != ""
	}
	return m[0], m[0] != ""
}

func (s compiledStep) mapTo(v string) (string, bool) {
	if to, ok := s.Table[v]; ok {
		return to, true
	}
	if s.Default != nil {
		return *s.Default, true
	}
	return "", false
}

// epoch writes a count of seconds or milliseconds since 1970 as an RFC 3339 text in UTC.
func epoch(op, v string) (string, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	switch {
	case err != nil:
		return "", false
	case op == OpEpochSecs:
		return epochText(n, 0, "2006-01-02T15:04:05Z")
	case op == OpEpochMillis:
		return epochText(n/1000, (n%1000)*int64(time.Millisecond), "2006-01-02T15:04:05.000Z")
	}
	return "", false
}

// epochText writes a time as an RFC 3339 text in UTC; a time outside the years 1 to 9999 has no text.
func epochText(sec, nsec int64, layout string) (string, bool) {
	if sec < -62135596800 || sec > 253402300799 {
		return "", false
	}
	return time.Unix(sec, nsec).UTC().Format(layout), true
}

// lastSegment is the part after the last "/" of a path or address, the query and the fragment taken off first, and a "/" at the
// end not counted.
func lastSegment(v string) (string, bool) {
	if i := strings.IndexAny(v, "?#"); i >= 0 {
		v = v[:i]
	}
	v = strings.TrimRight(v, "/")
	if i := strings.LastIndex(v, "/"); i >= 0 {
		v = v[i+1:]
	}
	if v == "" {
		return "", false
	}
	return v, true
}
