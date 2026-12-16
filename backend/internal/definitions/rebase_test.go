package definitions

import (
	"encoding/json"
	"sort"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// unionRows is a Rebase of the test: the body is {"rows":[...]} and two changes fit together when they add different rows.
func unionRows(kind string, base, head, branch json.RawMessage) (json.RawMessage, bool) {
	if kind != "rows" {
		return nil, false
	}
	read := func(b json.RawMessage) map[string]bool {
		var d struct{ Rows []string }
		_ = json.Unmarshal(b, &d)
		out := map[string]bool{}
		for _, r := range d.Rows {
			out[r] = true
		}
		return out
	}
	b, h, t := read(base), read(head), read(branch)
	out := map[string]bool{}
	for r := range h {
		out[r] = true
	}
	for r := range t {
		if !b[r] && h[r] {
			continue
		}
		out[r] = true
	}
	var rows []string
	for r := range out {
		rows = append(rows, r)
	}
	sort.Strings(rows)
	merged, _ := json.Marshal(map[string]any{"rows": rows})
	return merged, true
}

// [REQ-1703] A branch that changes an item the main line changed after its base is merged when the kind of the item is merged by row and the changes fit; the
// merged body is what the set holds, and a kind that is not merged that way is stale as before.
func TestTwoProposalsOfAnItemMergedByRowBothMerge(t *testing.T) {
	r := newRig(t)
	r.svc.rebase = unionRows
	first := r.apply(0, put("rows", "T", `{"rows":["a"]}`), put("other", "o", `{"v":1}`))
	item, other := r.idOf(first.Set, "T"), r.idOf(first.Set, "o")
	_, mine := r.propose("mine", putID(item, `{"rows":["a","b"]}`))
	_, theirs := r.propose("theirs", putID(item, `{"rows":["a","c"]}`))
	_, stale := r.propose("stale", putID(other, `{"v":2}`))
	mine, theirs, stale = r.approve(mine), r.approve(theirs), r.approve(stale)
	if _, err := r.svc.Merge(ctx, MergeInput{ProposalID: theirs.ID, Actor: bob}); err != nil {
		t.Fatal(err)
	}
	res, err := r.svc.Merge(ctx, MergeInput{ProposalID: mine.ID, Actor: bob})
	if err != nil {
		t.Fatalf("the second proposal of the same item: %v", err)
	}
	items, _ := r.svc.SetItems(ctx, res.Set.No)
	for _, it := range items {
		if it.ItemID == item && string(it.Body) != `{"rows":["a","b","c"]}` {
			t.Errorf("the merged body: %s", it.Body)
		}
	}
	// the other item was not changed on the main line, so it merges whole
	if _, err := r.svc.Merge(ctx, MergeInput{ProposalID: stale.ID, Actor: bob}); err != nil {
		t.Fatal(err)
	}
	_, a := r.propose("a", putID(other, `{"v":3}`))
	_, b := r.propose("b", putID(other, `{"v":4}`))
	a, b = r.approve(a), r.approve(b)
	if _, err := r.svc.Merge(ctx, MergeInput{ProposalID: a.ID, Actor: bob}); err != nil {
		t.Fatal(err)
	}
	_, err = r.svc.Merge(ctx, MergeInput{ProposalID: b.ID, Actor: bob})
	wantCode(t, err, kernel.CodeConflict)
}
