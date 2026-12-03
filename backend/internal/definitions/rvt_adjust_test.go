package definitions

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

// [REQ-799]
// The adjustment of a restore: the store calls it for every item that differs, with the item as the set and the head
// hold it, and lays what it says (another body, the head's body, no item) instead of the set's content. Without one
// the restore is what it was. The preview writes nothing.
func TestRvtARestoreAsksTheCallerAboutEveryItemThatDiffers(t *testing.T) {
	r := newRig(t)
	d1 := r.apply(0, put("k", "a", `{"v":1}`), put("k", "b", `{"v":1}`), put("k", "same", `{"v":1}`))
	a, b := r.idOf(d1.Set, "a"), r.idOf(d1.Set, "b")
	d2 := r.apply(1, putID(a, `{"v":2}`), Change{ItemID: b, Remove: true}, put("j", "c", `{"v":1}`))
	c := r.idOf(d2.Set, "c")

	plain, err := r.svc.RestoreEntries(ctx, RestoreInput{SetNo: 1})
	if err != nil {
		t.Fatal(err)
	}
	ops := func(entries []BranchEntry) map[string]Op {
		out := map[string]Op{}
		for _, e := range entries {
			out[e.ItemID] = e.Op
		}
		return out
	}
	if !reflect.DeepEqual(ops(plain), map[string]Op{a: OpModify, b: OpAdd, c: OpRemove}) {
		t.Fatalf("without an adjustment: %+v", plain)
	}
	var asked []string
	adjust := func(itemID, kind string, target, head *ResolvedItem) (json.RawMessage, bool, error) {
		asked = append(asked, itemID+"/"+kind)
		switch itemID {
		case a:
			if target == nil || head == nil || string(target.Body) != `{"v":1}` || string(head.Body) != `{"v":2}` {
				t.Errorf("a is given as both hold it: %+v %+v", target, head)
			}
			return json.RawMessage(`{ "v" : 3 }`), false, nil
		case b:
			return nil, true, nil
		}
		return head.Body, false, nil
	}
	got, err := r.svc.RestoreEntries(ctx, RestoreInput{SetNo: 1, Adjust: adjust})
	if err != nil || len(got) != 1 || got[0].ItemID != a || got[0].Op != OpModify || string(got[0].Body) != `{"v":3}` || got[0].BaseHash == "" {
		t.Fatalf("with the adjustment: %+v %v", got, err)
	}
	if !reflect.DeepEqual(asked, []string{a + "/k", b + "/k", c + "/j"}) {
		t.Errorf("the items that differ are asked about, in the order of their ids, with their kind: %v", asked)
	}
	if head, _, _ := r.svc.Head(ctx); head.No != 2 {
		t.Errorf("the preview wrote D-%d", head.No)
	}
	if open, _ := r.svc.Branches(ctx, BranchOpen); len(open) != 0 {
		t.Errorf("the preview opened a branch")
	}
	br, p, err := r.svc.Restore(ctx, RestoreInput{SetNo: 1, Actor: alice, Name: "one-shot/definitions-revert", Adjust: adjust})
	if err != nil || br.Name != "one-shot/definitions-revert" || br.RestoresSetNo != 1 || p.Origin != OriginRestore || len(br.Entries) != 1 {
		t.Fatalf("the branch of the restore: %+v %+v %v", br, p, err)
	}
	keep := func(_, _ string, target, head *ResolvedItem) (json.RawMessage, bool, error) {
		if head == nil {
			return nil, true, nil
		}
		return head.Body, false, nil
	}
	if _, _, err := r.svc.Restore(ctx, RestoreInput{SetNo: 1, Actor: alice, Adjust: keep}); !errors.Is(err, ErrNothingToRestore) {
		t.Errorf("an adjustment that keeps the head restores nothing: %v", err)
	}
	failed := errors.New("no")
	if _, err := r.svc.RestoreEntries(ctx, RestoreInput{SetNo: 1, Adjust: func(string, string, *ResolvedItem, *ResolvedItem) (json.RawMessage, bool, error) {
		return nil, false, failed
	}}); !errors.Is(err, failed) {
		t.Errorf("an error of the adjustment stops the restore: %v", err)
	}
	if _, err := r.svc.RestoreEntries(ctx, RestoreInput{SetNo: 1, Adjust: func(string, string, *ResolvedItem, *ResolvedItem) (json.RawMessage, bool, error) {
		return json.RawMessage(`{"v":`), false, nil
	}}); err == nil {
		t.Errorf("a body that is not JSON is refused")
	}
	if _, err := r.svc.RestoreEntries(ctx, RestoreInput{SetNo: 9}); code(err) != "not_found" {
		t.Errorf("a set that does not exist: %v", err)
	}
}
