package ingest

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// Path is a place inside a JSON value: the steps from the top, each the name of a key of an object or, when the value is
// an array, a position in it. The one grammar holds for the column paths of every adapter, for records_path of an HTTP
// dataset and for the paths into a response that the pagination reads (sources-and-adapters.md 3.2):
//
//	a.b                 the key b under the key a
//	a.0                 the first of the array under a
//	labels["app.name"]  the key app.name, a name with a dot in it, under labels (\" and \\ are the escapes)
//
//	property[?name=a.b].value  the key value of the one element of the array under property whose key name is the text a.b
//	                           (the text is bare up to the ], or in quotes: [?name="a]b"]; the key is bare, and then a path inside the
//	                           element: [?info.id=7] is the key id under the key info; or in quotes, and then one key with its dots:
//	                           [?"na.me"=x])
//
// A step that is [*] is a notation that is written down and not yet read; ParsePath refuses it with an error that says so.
// A step [?name=value] is kept in the path as a text that begins with filterMark (a key that begins with it cannot be named).
type Path []string

// filterMark begins the text of a step that picks an element of an array by the text of one of its keys: filterMark, the key,
// a NUL, the text it has to be. A NUL and no other mark, so that no key a person names is taken for it.
const filterMark = "\x00?"

// filterKeySep joins the steps of the key of a filter ([?a.b=c] is the steps a and b). No other mark is used for it: a name of a
// step cannot have it (a filter that has it is refused).
const filterKeySep = "\x01"

// MaxPathSteps is the most steps a path may have, and MaxFilterKeySteps the most steps the key of a [?key=value] may have.
const (
	MaxPathSteps      = 32
	MaxFilterKeySteps = 8
)

// filterOf reads a step that picks an element by a key (the second result is the key, the third the text it has to have). The key
// is the steps of a path inside the element, joined with filterKeySep.
func filterOf(step string) (name, value string, ok bool) {
	rest, ok := strings.CutPrefix(step, filterMark)
	if !ok {
		return "", "", false
	}
	name, value, _ = strings.Cut(rest, "\x00")
	return name, value, true
}

// HasFilter says whether a step of the path picks an element of an array by a key ([?name=value]).
func (p Path) HasFilter() bool {
	for _, st := range p {
		if _, _, ok := filterOf(st); ok {
			return true
		}
	}
	return false
}

// PathError says why a text is no path. Unsupported is true for the notation the grammar keeps for later.
type PathError struct {
	// Reason ends a sentence that starts with the path: "has an empty step".
	Reason string
	// Notation is the notation that is not read yet ([*] or [?...]), when Unsupported is set.
	Notation    string
	Unsupported bool
}

func (e *PathError) Error() string { return "path " + e.Reason }

// ParsePath reads the text of a path.
func ParsePath(s string) (Path, error) {
	if s == "" {
		return nil, &PathError{Reason: "is empty"}
	}
	var steps Path
	for i := 0; i < len(s); {
		step, n, err := nextStep(s[i:])
		if err != nil {
			return nil, err
		}
		steps = append(steps, step)
		if len(steps) > MaxPathSteps {
			return nil, &PathError{Reason: "has more than " + strconv.Itoa(MaxPathSteps) + " steps"}
		}
		i += n
		if i < len(s) && s[i] == '.' {
			i++
			if i == len(s) || s[i] == '[' {
				return nil, &PathError{Reason: "has an empty step"}
			}
		}
	}
	return steps, nil
}

// nextStep reads one step from the front of the text: a bare name up to the next dot or bracket, or a bracketed name.
func nextStep(s string) (step string, n int, err error) {
	if s[0] == '[' {
		return bracketStep(s)
	}
	j := strings.IndexAny(s, ".[")
	if j < 0 {
		j = len(s)
	}
	name := s[:j]
	switch {
	case name == "":
		return "", 0, &PathError{Reason: "has an empty step"}
	case strings.ContainsAny(name, `]"`):
		return "", 0, &PathError{Reason: `has a ] or a " outside a bracketed name; write a name with a dot as ["a.b"]`}
	case strings.HasPrefix(name, filterMark):
		return "", 0, &PathError{Reason: "has a name that begins with a NUL character"}
	}
	return name, j, nil
}

// bracketStep reads ["name"] from the front of the text.
func bracketStep(s string) (string, int, error) {
	switch {
	case strings.HasPrefix(s, "[*]"):
		return "", 0, &PathError{Reason: "uses [*], which is not read yet", Notation: "[*]", Unsupported: true}
	case strings.HasPrefix(s, "[?"):
		return filterStep(s)
	case !strings.HasPrefix(s, `["`):
		return "", 0, &PathError{Reason: `has a [ that does not begin a ["name"]; write the place in an array as a number after a dot (a.0)`}
	}
	return quotedName(s)
}

// quotedName reads "name"] from after the [ at the front of the text, with \" and \\ as the escapes.
func quotedName(s string) (string, int, error) {
	var name strings.Builder
	for i := 2; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
			if i >= len(s) || (s[i] != '"' && s[i] != '\\') {
				return "", 0, &PathError{Reason: `has a \ in a bracketed name that is not \" or \\`}
			}
			name.WriteByte(s[i])
		case '"':
			if i+1 >= len(s) || s[i+1] != ']' {
				return "", 0, &PathError{Reason: `has a bracketed name whose closing " is not followed by ]`}
			}
			if name.Len() == 0 {
				return "", 0, &PathError{Reason: "has an empty bracketed name"}
			}
			return name.String(), i + 2, nil
		default:
			name.WriteByte(s[i])
		}
	}
	return "", 0, &PathError{Reason: `has a bracketed name that is not closed by "]`}
}

// filterStep reads [?name=value] from the front of the text: the key and the text it has to have, each bare (the key up to the =,
// the text up to the ]) or in quotes with the escapes of a bracketed name.
func filterStep(s string) (string, int, error) {
	quoted := 2 < len(s) && s[2] == '"'
	name, value, end, err := filterPair(s)
	if err != nil {
		return "", 0, err
	}
	if name == "" {
		return "", 0, &PathError{Reason: "has a [?name=value with no name"}
	}
	if strings.ContainsRune(name, 0) || strings.ContainsRune(value, 0) || strings.Contains(name, filterKeySep) {
		return "", 0, &PathError{Reason: "has a NUL or a \\x01 character in [?name=value]"}
	}
	if !quoted {
		// A bare key is a path inside the element (a.b is the key b under the key a); a key in quotes is one key, with its dots.
		key, reason := bareFilterKey(name)
		if reason != "" {
			return "", 0, &PathError{Reason: reason}
		}
		name = key
	}
	return filterMark + name + "\x00" + value, end, nil
}

// filterPair reads the name and the text of [?name=value] from the front of s, and says where the step ends.
func filterPair(s string) (name, value string, end int, err error) {
	name, i, err := filterPart(s, 2, '=')
	if err != nil {
		return "", "", 0, err
	}
	if i >= len(s) || s[i] != '=' {
		return "", "", 0, &PathError{Reason: "has a [? that is not [?name=value]"}
	}
	value, i, err = filterPart(s, i+1, ']')
	if err != nil {
		return "", "", 0, err
	}
	if i >= len(s) || s[i] != ']' {
		return "", "", 0, &PathError{Reason: "has a [?name=value that is not closed by ]"}
	}
	return name, value, i + 1, nil
}

// bareFilterKey makes the key of a filter that is not in quotes into its steps, or says why it cannot.
func bareFilterKey(name string) (string, string) {
	parts := strings.Split(name, ".")
	if slices.Contains(parts, "") {
		return "", "has a key with an empty step in [?name=value]"
	}
	if len(parts) > MaxFilterKeySteps {
		return "", "has a key of more than " + strconv.Itoa(MaxFilterKeySteps) + " steps in [?name=value]"
	}
	return strings.Join(parts, filterKeySep), ""
}

// filterPart reads the name or the text of a [?name=value] that begins at i: in quotes, or bare up to the end mark.
func filterPart(s string, i int, end byte) (string, int, error) {
	if i < len(s) && s[i] == '"' {
		var b strings.Builder
		for i++; i < len(s); i++ {
			switch s[i] {
			case '\\':
				i++
				if i >= len(s) || (s[i] != '"' && s[i] != '\\') {
					return "", 0, &PathError{Reason: `has a \ in a quoted part of [?name=value] that is not \" or \\`}
				}
				b.WriteByte(s[i])
			case '"':
				return b.String(), i + 1, nil
			default:
				b.WriteByte(s[i])
			}
		}
		return "", 0, &PathError{Reason: `has a quoted part of [?name=value] that is not closed by "`}
	}
	j := strings.IndexByte(s[i:], end)
	if j < 0 {
		return "", 0, &PathError{Reason: "has a [?name=value that is not closed by ]"}
	}
	return s[i : i+j], i + j, nil
}

// segmentsOf reads the path of a column of a file of JSON lines. A path with no bracket is the dotted path it has always
// been. A path with a bracket is read by the grammar; one the grammar refuses stays the dotted path it was, so that a
// file definition that ran before runs the same.
func segmentsOf(p string) []string {
	if !strings.Contains(p, "[") {
		return strings.Split(p, ".")
	}
	if steps, err := ParsePath(p); err == nil {
		return steps
	}
	return strings.Split(p, ".")
}

// Lookup follows the path into a value that was decoded from JSON (maps, slices, strings, json.Number, bool, nil). A step that
// picks an element of an array by a key gives no value when no element or more than one has it.
func (p Path) Lookup(v any) (any, bool) {
	at, found, _ := p.look(v)
	return at, found
}

// look is Lookup that also says whether a step [?name=value] found more than one element (then found is false).
func (p Path) look(v any) (at any, found, many bool) {
	for _, seg := range p {
		if name, value, ok := filterOf(seg); ok {
			v, found, many = pickByKey(v, name, value)
		} else {
			v, found = child(v, seg)
		}
		if !found {
			return nil, false, many
		}
	}
	return v, true, false
}

// pickByKey is the one element of an array that is an object with the scalar value at the key; many says that more than one has it.
func pickByKey(v any, name, value string) (hit any, found, many bool) {
	list, isList := v.([]any)
	if !isList {
		return nil, false, false
	}
	key := strings.Split(name, filterKeySep)
	n := 0
	for _, e := range list {
		if _, isMap := e.(map[string]any); !isMap {
			continue
		}
		at, ok := e, true
		for _, step := range key {
			if at, ok = child(at, step); !ok {
				break
			}
		}
		if !ok {
			continue
		}
		if text, isScalar := scalarText(at); isScalar && text == value {
			hit = e
			n++
		}
	}
	return hit, n == 1, n > 1
}

// child is the value of a key of an object, or of an index of an array.
func child(v any, seg string) (any, bool) {
	switch x := v.(type) {
	case map[string]any:
		next, ok := x[seg]
		return next, ok
	case []any:
		i, err := strconv.Atoi(seg)
		if err != nil || i < 0 || i >= len(x) {
			return nil, false
		}
		return x[i], true
	}
	return nil, false
}

// scalarText is the text of a value that is a text, a number or a boolean; the second result is false for any other value.
func scalarText(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case json.Number:
		return x.String(), true
	case bool:
		return strconv.FormatBool(x), true
	}
	return "", false
}

// Pick follows the path to a scalar and gives its text. A value that is not a scalar, or is null or the empty text, is
// no value: the second result is false.
func (p Path) Pick(v any) (string, bool) {
	text, ok, _ := p.PickChecked(v)
	return text, ok
}

// PickChecked is Pick that also says whether the path found no value because a step [?name=value] found more than one element:
// the source does not say which one is meant, and a caller reports it as a problem.
func (p Path) PickChecked(v any) (text string, ok, ambiguous bool) {
	at, found, many := p.look(v)
	if !found {
		return "", false, many
	}
	switch x := at.(type) {
	case string:
		return x, x != "", false
	case json.Number:
		return x.String(), true, false
	case bool:
		return strconv.FormatBool(x), true, false
	}
	return "", false, false
}

// Array follows the path to an array. The empty path is the value itself.
func (p Path) Array(v any) ([]any, bool) {
	at, ok := p.Lookup(v)
	if !ok {
		return nil, false
	}
	list, isList := at.([]any)
	return list, isList
}

// pick follows a path of object names and array positions. A value that is not a scalar, or is null, is no value:
// the second result is false.
func pick(v any, path []string) (string, bool) { return Path(path).Pick(v) }
