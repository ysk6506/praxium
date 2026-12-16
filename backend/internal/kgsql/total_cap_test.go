package kgsql

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/query"
)

// [REQ-1501] [REQ-1502]
// A find counts exactly up to the cap and says "at least" above it, for the total and for each type; the items shape without counts_by_type has no counts.
func TestFindCountsUpToTheCapAndSaysAtLeastAboveIt(t *testing.T) {
	r := newRig(t, 9, 500)
	ctx := context.Background()
	const limit = 5
	capped, err := New(Config{Exec: r.exec, Registry: r.reg, Resolve: Catalog(r.pool), Clock: r.clock, TotalCap: limit})
	if err != nil {
		t.Fatal(err)
	}
	common := query.Common{KG: "main", Shape: query.ShapeItems, Limit: 3}

	full, err := r.rd.Find(ctx, everything, query.FindInput{Common: common, CountsByType: true})
	if err != nil {
		t.Fatal(err)
	}
	fullTotal := full.Meta.ResultComplete.Total
	if fullTotal <= limit || full.Meta.ResultComplete.TotalRelation != query.TotalEqual {
		t.Fatalf("the world has %d objects (%q), it has to have more than the cap", fullTotal, full.Meta.ResultComplete.TotalRelation)
	}

	// the total alone: the statement stops at the cap, the page is the same and there are no counts
	cut, err := capped.Find(ctx, everything, query.FindInput{Common: common})
	if err != nil {
		t.Fatal(err)
	}
	rc := cut.Meta.ResultComplete
	if rc.Total != limit || rc.TotalRelation != query.TotalAtLeast || cut.Data.HasCounts || len(cut.Data.CountsByType) != 0 {
		t.Fatalf("capped total %d %q counts %v %+v", rc.Total, rc.TotalRelation, cut.Data.HasCounts, cut.Data.CountsByType)
	}
	if got, want := len(cut.Data.Items), common.Limit; got != want || cut.Meta.ResultComplete.NextCursor == nil {
		t.Fatalf("the page is not cut by the cap: %d items, next %v", got, cut.Meta.ResultComplete.NextCursor)
	}

	// below the cap the total is exact
	one, err := capped.Find(ctx, everything, query.FindInput{Common: query.Common{KG: "main", Shape: query.ShapeItems, Limit: 3}, ObjectType: full.Data.CountsByType[len(full.Data.CountsByType)-1].ObjectType})
	if err != nil {
		t.Fatal(err)
	}
	want := full.Data.CountsByType[len(full.Data.CountsByType)-1]
	if want.Count <= limit && (one.Meta.ResultComplete.Total != want.Count || one.Meta.ResultComplete.TotalRelation != query.TotalEqual) {
		t.Fatalf("a type under the cap: %d %q, want %d eq", one.Meta.ResultComplete.Total, one.Meta.ResultComplete.TotalRelation, want.Count)
	}

	// counts by type: each type is exact up to the cap and at least above it
	counted, err := capped.Find(ctx, everything, query.FindInput{Common: common, CountsByType: true})
	if err != nil {
		t.Fatal(err)
	}
	exact := map[string]int{}
	for _, c := range full.Data.CountsByType {
		exact[c.ObjectType] = c.Count
	}
	if !counted.Data.HasCounts || len(counted.Data.CountsByType) != len(full.Data.CountsByType) {
		t.Fatalf("the counts: %v %d types, want %d", counted.Data.HasCounts, len(counted.Data.CountsByType), len(full.Data.CountsByType))
	}
	for _, c := range counted.Data.CountsByType {
		switch n := exact[c.ObjectType]; {
		case n > limit && (c.Count != limit || c.CountRelation != query.TotalAtLeast):
			t.Errorf("%s has %d: counted %d %q", c.ObjectType, n, c.Count, c.CountRelation)
		case n <= limit && (c.Count != n || c.CountRelation != query.TotalEqual):
			t.Errorf("%s has %d: counted %d %q", c.ObjectType, n, c.Count, c.CountRelation)
		}
	}
	if rc := counted.Meta.ResultComplete; rc.Total != limit || rc.TotalRelation != query.TotalAtLeast {
		t.Errorf("the total with counts: %d %q", rc.Total, rc.TotalRelation)
	}
}
