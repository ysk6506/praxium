package definitions

import "testing"

// The test of the mark of the head of the memory store (ADR-0162). It adds no helper and declares no method.

// [REQ-796]
// The memory store marks its head by its number: "D-0" before the first set, the same while no write moves the head, and another once one
// does.
func TestRldTheMemoryStoreMarksItsHeadByItsNumber(t *testing.T) {
	s := NewMemoryStore()
	var marker HeadMarker = s
	if mark, err := marker.HeadMark(ctx); err != nil || mark != "D-0" {
		t.Fatalf("an empty store: %q %v", mark, err)
	}
	r1 := rev("a", 1, "k", `{"x":1}`)
	if err := s.Commit(ctx, Write{Items: []Item{{ID: "a", Kind: "k", Name: "a"}}, Revisions: []Revision{r1}, Set: firstSet(r1), Head: &HeadMove{New: 1}}); err != nil {
		t.Fatal(err)
	}
	if mark, err := marker.HeadMark(ctx); err != nil || mark != "D-1" {
		t.Fatalf("after the first set: %q %v", mark, err)
	}
	if err := s.Commit(ctx, Write{Counters: []CounterWrite{{Name: "n", Value: 3}}}); err != nil {
		t.Fatal(err)
	}
	if mark, err := marker.HeadMark(ctx); err != nil || mark != "D-1" {
		t.Errorf("after a write that does not move the head: %q %v", mark, err)
	}
}
