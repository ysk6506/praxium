package definitions

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// tape is an auditor that keeps what it is told.
type tape struct {
	mu      sync.Mutex
	changes []ChangeRecord
	exports []ExportRecord
}

func (t *tape) Changed(_ context.Context, r ChangeRecord) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.changes = append(t.changes, r)
}

func (t *tape) Exported(_ context.Context, r ExportRecord) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.exports = append(t.exports, r)
}

func byID(items []ItemChange) map[string]ItemChange {
	out := map[string]ItemChange{}
	for _, it := range items {
		out[it.ItemID] = it
	}
	return out
}

// [REQ-164] [REQ-1680]
func TestAudAnApplyTellsWhoChangedWhichItemsAndWhichFields(t *testing.T) {
	r := newRig(t)
	tp := &tape{}
	r.svc.SetAuditor(tp)
	d1 := r.apply(0, put("source", "s", `{"host":"a.example.test","connection":{"port":1,"user":"u"}}`), put("mapping", "m", `{"v":1}`))
	s, m := r.idOf(d1.Set, "s"), r.idOf(d1.Set, "m")
	if len(tp.changes) != 1 || tp.changes[0].SetNo != 1 || tp.changes[0].Actor.ID != "alice" || tp.changes[0].Origin != OriginChange {
		t.Fatalf("the first set: %+v", tp.changes)
	}
	for _, it := range tp.changes[0].Items {
		if it.Op != OpAdded || it.Revision != 1 || len(it.Keys) != 0 {
			t.Errorf("a new item names no field: %+v", it)
		}
	}
	r.apply(1, putID(s, `{"host":"a.example.test","connection":{"port":2,"user":"u"},"note":"x"}`), Change{ItemID: m, Remove: true})
	got := tp.changes[1]
	items := byID(got.Items)
	if got.SetNo != 2 || got.ParentSetNo != 1 || items[s].Op != OpChanged || items[s].Kind != "source" || items[s].Name != "s" || items[s].Revision != 2 {
		t.Fatalf("the second set: %+v", got)
	}
	if want := []string{"connection.port", "note"}; !reflect.DeepEqual(items[s].Keys, want) {
		t.Errorf("the fields that changed: %v, want %v", items[s].Keys, want)
	}
	if items[m].Op != OpRemoved || items[m].Kind != "mapping" {
		t.Errorf("a removal: %+v", items[m])
	}
	r.apply(2, putID(s, `{"host":"a.example.test","connection":{"port":2,"user":"u"},"note":"x"}`))
	if len(tp.changes) != 2 {
		t.Errorf("a change that changes nothing is not told: %d", len(tp.changes))
	}
}

// [REQ-164] [REQ-1680] [REQ-1682]
func TestAudNoValueIsTold(t *testing.T) {
	r := newRig(t)
	tp := &tape{}
	r.svc.SetAuditor(tp)
	d1 := r.apply(0, put("source", "s", `{"password_ref":"never-told-1","token":"never-told-2"}`))
	s := r.idOf(d1.Set, "s")
	r.apply(1, putID(s, `{"password_ref":"never-told-3","token":"never-told-4"}`))
	for _, c := range tp.changes {
		text, _ := json.Marshal(c)
		if strings.Contains(string(text), "never-told") {
			t.Fatalf("a value is in the record: %s", text)
		}
	}
}

// [REQ-164] [REQ-1680]
func TestAudAMergeARevertAndTheRestoreAreToldWithTheirOrigin(t *testing.T) {
	r := newRig(t)
	tp := &tape{}
	r.svc.SetAuditor(tp)
	d1 := r.apply(0, put("k", "a", `{"v":1}`))
	a := r.idOf(d1.Set, "a")
	_, p := r.propose("one", putID(a, `{"v":2}`))
	p = r.approve(p)
	if _, err := r.svc.Merge(ctx, MergeInput{ProposalID: p.ID, Actor: bob}); err != nil {
		t.Fatal(err)
	}
	merged := tp.changes[len(tp.changes)-1]
	if merged.SetNo != 2 || merged.ProposalID != p.ID || merged.Actor.ID != "bob" || !reflect.DeepEqual(byID(merged.Items)[a].Keys, []string{"v"}) {
		t.Fatalf("the merge: %+v", merged)
	}
	_, rp, err := r.svc.Restore(ctx, RestoreInput{SetNo: 1, Actor: alice, Name: "revert"})
	if err != nil {
		t.Fatal(err)
	}
	rp = r.approve(rp)
	if _, err := r.svc.Merge(ctx, MergeInput{ProposalID: rp.ID, Actor: bob}); err != nil {
		t.Fatal(err)
	}
	if got := tp.changes[len(tp.changes)-1]; got.SetNo != 3 || got.Origin != OriginRestore || got.ProposalID != rp.ID {
		t.Fatalf("the restore: %+v", got)
	}
}

// [REQ-164] [REQ-1680]
func TestAudAnExportIsToldAndAFailedWriteIsNot(t *testing.T) {
	r := newRig(t)
	tp := &tape{}
	r.svc.SetAuditor(tp)
	r.svc.RecordExport(ctx, alice, 3, nil)
	if len(tp.exports) != 0 {
		t.Fatal("an export of nothing is not told")
	}
	r.svc.RecordExport(ctx, alice, 3, []ExportedItem{{ItemID: "i", Kind: "k", Name: "n", Revision: 2}})
	if len(tp.exports) != 1 || tp.exports[0].SetNo != 3 || tp.exports[0].Actor.ID != "alice" || tp.exports[0].Items[0].ItemID != "i" || tp.exports[0].At.IsZero() {
		t.Fatalf("the export: %+v", tp.exports)
	}
	_, err := r.svc.Apply(ctx, ApplyInput{ExpectHead: 5, Changes: []Change{put("k", "a", `{}`)}, Actor: alice})
	wantCode(t, err, "conflict")
	if len(tp.changes) != 0 {
		t.Error("a change that was refused is not told")
	}
}

// [REQ-164] [REQ-1680]
func TestAudALongChangeNamesAtMostTheLimitAndCountsTheRest(t *testing.T) {
	r := newRig(t)
	tp := &tape{}
	r.svc.SetAuditor(tp)
	var cs []Change
	for i := 0; i < MaxAuditItems+7; i++ {
		cs = append(cs, put("k", "n"+string(rune('a'+i%26))+strings.Repeat("x", i/26), `{}`))
	}
	r.apply(0, cs...)
	c := tp.changes[0]
	if len(c.Items) != MaxAuditItems || c.Omitted != 7 {
		t.Errorf("%d items, %d omitted", len(c.Items), c.Omitted)
	}
	if keys := changedKeys(json.RawMessage(`[1]`), json.RawMessage(`[2]`)); !reflect.DeepEqual(keys, []string{"(document)"}) {
		t.Errorf("a document that is not an object: %v", keys)
	}
}

// [REQ-1682]
func TestAudAChangedFieldIsNamedAtMostThreeLevelsDeep(t *testing.T) {
	got := changedKeys(json.RawMessage(`{"a":{"b":{"c":{"d":1}}}}`), json.RawMessage(`{"a":{"b":{"c":{"d":2}}}}`))
	if want := []string{"a.b.c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the fields that changed: %v, want %v", got, want)
	}
}
