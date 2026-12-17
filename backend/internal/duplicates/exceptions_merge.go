package duplicates

import (
	"encoding/json"
	"reflect"
	"sort"
)

// MergeExceptions merges two changes of the item of the exceptions of a type that both started from base: head is what the main line holds now and branch what a
// proposal wants. The merge is by row (ADR-0242 decision 3): two changes of different pairs fit together, and two that decide the same pair differently are a
// conflict, which is told by the key of the row. The merge of two equal changes is the change.
func MergeExceptions(base, head, branch ExceptionsDoc) (ExceptionsDoc, []string) {
	keys := map[string]bool{}
	rows := map[string]map[string]ExceptionRow{"base": {}, "head": {}, "branch": {}}
	for name, d := range map[string]ExceptionsDoc{"base": base, "head": head, "branch": branch} {
		for _, r := range d.Rows {
			rows[name][r.Key()] = r
			keys[r.Key()] = true
		}
	}
	out := ExceptionsDoc{Type: head.Type}
	if out.Type == "" {
		out.Type = branch.Type
	}
	var conflicts []string
	for key := range keys {
		b, bok := rows["base"][key]
		h, hok := rows["head"][key]
		t, tok := rows["branch"][key]
		pick, ok := pickRow(b, bok, h, hok, t, tok)
		if !ok {
			conflicts = append(conflicts, key)
			continue
		}
		if pick != nil {
			out.Rows = append(out.Rows, *pick)
		}
	}
	sort.Strings(conflicts)
	return out.Normalize(), conflicts
}

// pickRow chooses the row of one key: the side that changed it, either when both made the same change, and no one (false) when they changed it in two ways. A nil row is
// a row that is not there.
func pickRow(b ExceptionRow, bok bool, h ExceptionRow, hok bool, t ExceptionRow, tok bool) (*ExceptionRow, bool) {
	same := func(x ExceptionRow, xok bool, y ExceptionRow, yok bool) bool {
		return xok == yok && (!xok || reflect.DeepEqual(x, y))
	}
	choose := func(r ExceptionRow, ok bool) (*ExceptionRow, bool) {
		if !ok {
			return nil, true
		}
		return &r, true
	}
	switch {
	case same(h, hok, t, tok):
		return choose(h, hok)
	case same(b, bok, h, hok):
		return choose(t, tok)
	case same(b, bok, t, tok):
		return choose(h, hok)
	}
	return nil, false
}

// RebaseBody is the merge of the bodies of an item (the base the branch started from, the one the main line holds, the one the branch wants), for the definitions to
// put in a branch that the main line has gone past. A body that is no document of the kind, or two that decide a pair in two ways, is not merged (false) and the branch is
// stale as it is for any other item.
func RebaseBody(base, head, branch []byte) ([]byte, bool) {
	var b, h, t ExceptionsDoc
	if len(base) > 0 && json.Unmarshal(base, &b) != nil || json.Unmarshal(head, &h) != nil || json.Unmarshal(branch, &t) != nil {
		return nil, false
	}
	if b.Type == "" {
		b.Type = h.Type
	}
	merged, conflicts := MergeExceptions(b, h, t)
	if len(conflicts) > 0 {
		return nil, false
	}
	body, err := merged.Marshal()
	return body, err == nil
}
