package ingest

import (
	"strconv"
	"strings"
)

// The path of a value a step takes from the records of the step before (ADR-0239): the grammar of a column path, with a [*] that
// may be written once (a record then gives several values, one for each element of the array before it), and ^ steps in front
// that read the values the earlier steps were asked with (^. is the step before, ^.^. the one before that).

// UpKey is the name under which the values of the earlier steps, as a map, hold the map of the step before them.
const UpKey = "\x00up"

// ValuePath is a path of a value that has been read. Up counts the ^ in front; Pre leads to the value, or to the array when Star is
// set, and Post leads from an element of that array to the value (empty for the element itself).
type ValuePath struct {
	Up   int
	Pre  Path
	Star bool
	Post Path
	// transform is what the text of a value is passed through (from.transform, ADR-0251); none for a path that gives the value as it is.
	transform compiledTransform
}

// HasTransform says that the value the path reads is passed through a transform.
func (v ValuePath) HasTransform() bool { return len(v.transform) > 0 }

// Transform passes the text of a value through the transform of the path; false means the transform gave no value.
func (v ValuePath) Transform(text string) (string, bool) { return v.transform.apply(text) }

// ParseValuePath reads a path of a value. outer says that ^ is read (the records have an outer record, or the values of the steps
// before); where it is not, the text is a path as ParsePath reads it, with [*] added.
func ParseValuePath(s string, outer bool) (ValuePath, error) {
	if s == SelfPath {
		return ValuePath{}, nil
	}
	steps, err := scanPath(s)
	if err != nil {
		return ValuePath{}, err
	}
	if len(steps) > MaxPathSteps {
		return ValuePath{}, &PathError{Reason: "has more than " + strconv.Itoa(MaxPathSteps) + " steps"}
	}
	var v ValuePath
	for i, st := range steps {
		if err := v.add(st, i, outer); err != nil {
			return ValuePath{}, err
		}
	}
	return v, v.check()
}

// add puts a step of the text on the path: a ^ in front, the [*], or a name before or after the [*].
func (v *ValuePath) add(st rawStep, i int, outer bool) error {
	switch {
	case st.star && v.Star:
		return &PathError{Reason: "uses [*] more than once; one array is walked for the values, and no more"}
	case st.star:
		v.Star = true
	case outer && st.bare && st.name == "^":
		if len(v.Pre) != 0 || v.Star || i != v.Up {
			return &PathError{Reason: `has a ^ that is not at the front; a key that is named ^ is written ["^"]`}
		}
		v.Up++
	case v.Star:
		v.Post = append(v.Post, st.name)
	default:
		v.Pre = append(v.Pre, st.name)
	}
	return nil
}

// check says what is wrong with a path that has been read as a whole.
func (v ValuePath) check() error {
	switch {
	case v.Up > 0 && len(v.Pre) == 0 && !v.Star:
		return &PathError{Reason: "is ^ alone; name a value (^.name)"}
	case v.Star && len(v.Pre) == 0 && v.Up == 0:
		return &PathError{Reason: "has [*] with nothing before it; name the array (links[*].href)"}
	}
	return nil
}

// Values gives the values the path leads to in a record: one, or one for each element of the array when the path has [*]. up is
// the map of the values the record was asked with, which a path that begins with ^ reads (a record that is an element of an array
// opened in a record has that record there, as a column path reads it). The values are what the record has, an object or an
// array among them, and the caller decides what is a value that is sent.
func (v ValuePath) Values(rec, up any) []any {
	src := rec
	if v.Up > 0 {
		src = up
		for i := 1; i < v.Up; i++ {
			m, _ := src.(map[string]any)
			src = m[UpKey]
		}
	}
	at, found := v.Pre.Lookup(src)
	if !found {
		return nil
	}
	if !v.Star {
		return []any{at}
	}
	list, ok := at.([]any)
	if !ok {
		return nil
	}
	out := make([]any, 0, len(list))
	for _, e := range list {
		if len(v.Post) == 0 {
			out = append(out, e)
			continue
		}
		if x, ok := v.Post.Lookup(e); ok {
			out = append(out, x)
		}
	}
	return out
}

// String is the path as it is written, for a message.
func (v ValuePath) String() string {
	var b strings.Builder
	b.WriteString(strings.Repeat("^.", v.Up))
	b.WriteString(strings.Join(v.Pre, "."))
	if v.Star {
		b.WriteString("[*]")
		if len(v.Post) > 0 {
			b.WriteString("." + strings.Join(v.Post, "."))
		}
	}
	return b.String()
}
