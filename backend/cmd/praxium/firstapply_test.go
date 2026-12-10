package main

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-221] [REQ-220]
// What a change reaches by the lineage: a source that changed, the source of a mapping that changed, the sources whose mappings give an object of a type whose
// properties changed. A source that nothing of the change reaches is not held, and what is gone reaches nothing.
func TestFirstApplyReachesOnlyTheSourcesTheChangeReaches(t *testing.T) {
	s, _, _ := diDesk(t)
	ctx := context.Background()
	in := httpapi.ItemsInput{Message: "two sources", Items: []httpapi.ItemInput{
		{Kind: "source", Name: "src_a", Body: diBody(impSource("src_a", "ds_a"))}, {Kind: "mapping", Name: "m_a", Body: diBody(impMapping("m_a", impFeed("f_a", "ds_a")))},
		{Kind: "source", Name: "src_b", Body: diBody(impSource("src_b", "ds_b"))}, {Kind: "mapping", Name: "m_b", Body: diBody(impMapping("m_b", impFeed("f_b", "ds_b")))},
	}}
	if _, err := s.Apply(ctx, in, diBoth); err != nil {
		t.Fatal(err)
	}
	st, _, err := s.head(ctx)
	if err != nil || !st.hasHead {
		t.Fatalf("the head: %v", err)
	}
	reach := func(entries ...definitions.BranchEntry) []string {
		t.Helper()
		got, err := reachedSources(ctx, st, st.head.No, entries)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	eq := func(got []string, want ...string) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}
	if got := reach(definitions.BranchEntry{Kind: "mapping", Name: "m_a", Op: definitions.OpModify}); !eq(got, "src_a") {
		t.Errorf("a mapping reaches its source: %v", got)
	}
	if got := reach(definitions.BranchEntry{Kind: "source", Name: "src_b", Op: definitions.OpModify}); !eq(got, "src_b") {
		t.Errorf("a source reaches itself: %v", got)
	}
	if got := reach(definitions.BranchEntry{Kind: "mapping", Name: "m_a", Op: definitions.OpModify}, definitions.BranchEntry{Kind: "source", Name: "src_b", Op: definitions.OpModify}); !eq(got, "src_a", "src_b") {
		t.Errorf("two changes, two sources, in order: %v", got)
	}
	if got := reach(definitions.BranchEntry{ItemID: "ov.PhysicalServer", Kind: model.OverlayKind, Name: "PhysicalServer", Op: definitions.OpModify}); !eq(got, "src_a", "src_b") {
		t.Errorf("a type reaches every source whose mapping gives it: %v", got)
	}
	if got := reach(definitions.BranchEntry{Kind: "mapping", Name: "m_a", Op: definitions.OpRemove}, definitions.BranchEntry{Kind: definitions.KindSavedQuery, Name: "q"}); len(got) != 0 {
		t.Errorf("what is gone and what no run reads reach nothing: %v", got)
	}
}

// [REQ-478] [REQ-221]
// A mapping that reads the datasets of two sources reaches both of them: a change of that mapping holds the first apply for each source it reads.
func TestFirstApplyOfAMappingOfSeveralSourcesReachesEachSource(t *testing.T) {
	s, _, _ := diDesk(t)
	ctx := context.Background()
	in := httpapi.ItemsInput{Message: "a mapping of two sources", Items: []httpapi.ItemInput{
		{Kind: "source", Name: "src_a", Body: diBody(impSource("src_a", "ds_a"))},
		{Kind: "source", Name: "src_b", Body: diBody(impSource("src_b", "ds_b"))},
		{Kind: "source", Name: "src_c", Body: diBody(impSource("src_c", "ds_c"))},
		{Kind: "mapping", Name: "m_ab", Body: diBody(impMapping("m_ab", impFeed("f_a", "src_a.ds_a"), impFeed("f_b", "src_b.ds_b")))},
	}}
	if _, err := s.Apply(ctx, in, diBoth); err != nil {
		t.Fatal(err)
	}
	st, _, err := s.head(ctx)
	if err != nil || !st.hasHead {
		t.Fatalf("the head: %v", err)
	}
	got, err := reachedSources(ctx, st, st.head.No, []definitions.BranchEntry{{Kind: "mapping", Name: "m_ab", Op: definitions.OpModify}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "src_a" || got[1] != "src_b" {
		t.Errorf("a mapping of two sources reaches %v", got)
	}
}
