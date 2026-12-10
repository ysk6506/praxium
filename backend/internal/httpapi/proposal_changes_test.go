package httpapi_test

import (
	"fmt"
	"testing"
)

// putBody is a change that writes a note with a body.
func putBody(name, body string) string {
	return `[{"kind":"note","name":"` + name + `","schema_version":1,"body":` + body + `}]`
}

// mergeNote makes a note exist on the main line through the routes, or changes it when id is the one it has, and gives the id of the item.
func mergeNote(t *testing.T, e *dfcEnv, id, name, body string) string {
	t.Helper()
	change := putBody(name, body)
	if id != "" {
		change = `[{"item_id":"` + id + `","kind":"note","name":"` + name + `","schema_version":1,"body":` + body + `}]`
	}
	branch, p, h, _ := e.open("ed1", "make-"+name, change)
	e.review("ed1", p)
	if st, out := e.call("ap1", "POST", "/v1/proposals/"+p+":approve", "", `{"content_hash":"`+h+`"}`); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	if st, out := e.call("ed1", "POST", "/v1/proposals/"+p+":merge", "", `{}`); st != 200 {
		t.Fatalf("merge: %d %v", st, out)
	}
	_, out := e.call("viewer", "GET", "/v1/branches/"+branch, "", "")
	return dfcStr(dfcData(out)["items"].([]any)[0].(map[string]any), "item_id")
}

// [REQ-1324]
// A reviewer reads what a proposal changes item by item: the item added with its document, the item modified with the values that differ by their pointers and the
// revisions it started from and the head holds, the item removed; and sees that the main line moved under an item. The answers fit the contract and the list is
// filtered and sorted like the others.
func TestAProposalListsWhatItChangesItemByItem(t *testing.T) {
	e := dfcNew(t, false, nil)
	keptID := mergeNote(t, e, "", "kept", `{"a":1,"b":{"c":true}}`)
	goneID := mergeNote(t, e, "", "gone", `{"x":1}`)
	// the proposal starts from the set that has both notes: it changes one, removes one and adds one
	_, p, _, _ := e.open("ed1", "three-ways", `[{"item_id":"`+keptID+`","kind":"note","name":"kept","schema_version":1,"body":{"a":2,"b":{"c":true},"d":[1]}},
		{"item_id":"`+goneID+`","remove":true},{"kind":"note","name":"fresh","schema_version":1,"body":{"n":"new"}}]`)
	st, out := e.call("viewer", "GET", "/v1/proposals/"+p+"/changes", "/v1/proposals/{proposal_id}/changes", "")
	items, _ := out["data"].([]any)
	if st != 200 || len(items) != 3 {
		t.Fatalf("changes: %d %v", st, out)
	}
	byName := map[string]map[string]any{}
	for _, it := range items {
		m := it.(map[string]any)
		byName[fmt.Sprint(m["name"])] = m
	}
	kept, fresh, gone := byName["kept"], byName["fresh"], byName["gone"]
	if kept == nil || fresh == nil || gone == nil {
		t.Fatalf("the items: %v", byName)
	}
	if kept["change"] != "modified" || kept["base_revision"] != float64(1) || kept["head_revision"] != float64(1) || kept["base_moved"] != false || kept["changes_count"] != float64(2) {
		t.Fatalf("the modified item: %v", kept)
	}
	ch := kept["changes"].([]any)
	if first := ch[0].(map[string]any); first["pointer"] != "/a" || first["op"] != "replace" || first["before"] != float64(1) || first["after"] != float64(2) {
		t.Fatalf("the value that changed: %v", ch)
	}
	if second := ch[1].(map[string]any); second["pointer"] != "/d" || second["op"] != "add" {
		t.Fatalf("the field that was added: %v", ch)
	}
	if fresh["change"] != "added" || fresh["base_revision"] != nil || fresh["head_revision"] != nil || fresh["base_content_hash"] != nil {
		t.Fatalf("the added item: %v", fresh)
	}
	if only := fresh["changes"].([]any); len(only) != 1 || only[0].(map[string]any)["pointer"] != "" || only[0].(map[string]any)["after"].(map[string]any)["n"] != "new" {
		t.Fatalf("the document of an added item: %v", fresh["changes"])
	}
	if gone["change"] != "removed" || gone["base_revision"] != float64(1) || gone["content_hash"] != nil {
		t.Fatalf("the removed item: %v", gone)
	}
	if only := gone["changes"].([]any); len(only) != 1 || only[0].(map[string]any)["op"] != "remove" || only[0].(map[string]any)["before"].(map[string]any)["x"] != float64(1) || only[0].(map[string]any)["after"] != nil {
		t.Fatalf("the document of a removed item: %v", gone["changes"])
	}
	if meta := out["meta"].(map[string]any); meta["proposal_content_hash"] == "" || meta["proposal_id"] != p {
		t.Fatalf("meta: %v", meta)
	}

	// filters, sort, fields
	if st, out = e.call("viewer", "GET", "/v1/proposals/"+p+"/changes?filter[change][equals]=added&fields=item_id,name,change", "", ""); st != 200 ||
		len(out["data"].([]any)) != 1 || out["data"].([]any)[0].(map[string]any)["changes"] != nil {
		t.Fatalf("filter and fields: %d %v", st, out)
	}
	if st, out = e.call("viewer", "GET", "/v1/proposals/"+p+"/changes?sort=-name", "", ""); st != 200 || out["data"].([]any)[0].(map[string]any)["name"] != "kept" {
		t.Fatalf("sort: %d %v", st, out)
	}
	if st, _ = e.call("viewer", "GET", "/v1/proposals/"+p+"/changes?filter[change][equals]=added&sort=name&fields=nope", "", ""); st != 400 {
		t.Fatalf("a field the list does not have: %d", st)
	}

	// the main line moves under the item the proposal modifies: the revision of the head is not the one it started from
	mergeNote(t, e, keptID, "kept", `{"a":9,"b":{"c":true}}`)
	st, out = e.call("viewer", "GET", "/v1/proposals/"+p+"/changes?filter[base_moved][equals]=true", "/v1/proposals/{proposal_id}/changes", "")
	moved := out["data"].([]any)
	if st != 200 || len(moved) != 1 || moved[0].(map[string]any)["name"] != "kept" || moved[0].(map[string]any)["head_revision"] != float64(2) || moved[0].(map[string]any)["base_revision"] != float64(1) {
		t.Fatalf("the item the main line moved under: %d %v", st, out)
	}
	if st, _ = e.call("viewer", "GET", "/v1/proposals/P-999999/changes", "", ""); st != 404 {
		t.Fatalf("a proposal that is not there: %d", st)
	}
}
