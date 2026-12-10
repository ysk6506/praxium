package httpapi

import (
	"bytes"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// bodyChange is one difference between two documents: where (a JSON Pointer), what happened to the value there (add, remove or replace) and the value
// before and after.
type bodyChange struct {
	Pointer string
	Op      string
	Before  any
	After   any
}

// diffBodies lists what differs between two documents, by the pointer of the smallest value that differs: an object is compared by its fields, an array of
// the same length by its places, and any other change is the replacement of the value at the pointer.
func diffBodies(before, after json.RawMessage) ([]bodyChange, error) {
	var a, b any
	if err := decodeUseNumber(before, &a); err != nil {
		return nil, err
	}
	if err := decodeUseNumber(after, &b); err != nil {
		return nil, err
	}
	out := []bodyChange{}
	diffValue("", a, b, &out)
	return out, nil
}

func decodeUseNumber(raw json.RawMessage, v *any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(v)
}

func escapePointer(s string) string {
	return strings.NewReplacer("~", "~0", "/", "~1").Replace(s)
}

func diffValue(ptr string, a, b any, out *[]bodyChange) {
	switch x := a.(type) {
	case map[string]any:
		if y, ok := b.(map[string]any); ok {
			diffObjects(ptr, x, y, out)
			return
		}
	case []any:
		if y, ok := b.([]any); ok && len(x) == len(y) {
			for i := range x {
				diffValue(ptr+"/"+strconv.Itoa(i), x[i], y[i], out)
			}
			return
		}
	}
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if !bytes.Equal(ja, jb) {
		*out = append(*out, bodyChange{Pointer: ptr, Op: "replace", Before: a, After: b})
	}
}

// diffObjects compares two objects by their fields, in the order of the names.
func diffObjects(ptr string, x, y map[string]any, out *[]bodyChange) {
	keys := map[string]bool{}
	for k := range x {
		keys[k] = true
	}
	for k := range y {
		keys[k] = true
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		av, inA := x[k]
		bv, inB := y[k]
		p := ptr + "/" + escapePointer(k)
		switch {
		case !inA:
			*out = append(*out, bodyChange{Pointer: p, Op: "add", After: bv})
		case !inB:
			*out = append(*out, bodyChange{Pointer: p, Op: "remove", Before: av})
		default:
			diffValue(p, av, bv, out)
		}
	}
}
