package duplicates_test

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
)

// [REQ-2030]
// Nothing is computed again without end: a merge that keeps coming back to be computed under one definition set is computed a few times, and then the job stops and says of
// the decision that it is blocked.
func TestARangeThatKeepsComingBackIsGivenUpAndSaid(t *testing.T) {
	j, a, b := newJobRig(t)
	runs := 0
	j.rec.Repeats = &duplicates.Repeats{}
	j.rec.Recompute = func(context.Context, graph.KGID) (bool, error) { runs++; return true, nil }
	j.decide(a, b, duplicates.VerdictSame)
	if err := j.a.Release(j.ctx, j.lease); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if _, err := j.rec.Pass(j.ctx, j.kg.ID); err != nil {
			t.Fatal(err)
		}
		recs, err := j.ledger.Records(j.ctx, j.kg.ID)
		if err != nil || len(recs) != 1 {
			t.Fatalf("the merges: %+v %v", recs, err)
		}
		if err := j.ledger.Merged(j.ctx, j.kg.ID, recs[0]); err != nil { // something writes the record again: it waits to be computed again
			t.Fatal(err)
		}
	}
	if runs == 0 || runs > 6 {
		t.Fatalf("%d runs computed the one merge", runs)
	}
}
