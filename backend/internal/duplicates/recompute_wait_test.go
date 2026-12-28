package duplicates_test

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
)

// [REQ-2027]
// A range does not wait for a turn of its own: while the runs of collections follow one another and no run of a decision gets to start, the next run that computes takes
// the range, and the decision is applied when that run has applied it. A run that works by definitions from before the decision leaves it alone.
func TestTheRangeOfAMergeIsTakenByTheNextRunThatComputes(t *testing.T) {
	j, a, b := newJobRig(t)
	j.rec.Recompute = func(context.Context, graph.KGID) (bool, error) { return false, nil } // every source has a run that is not over, pass after pass
	j.decide(a, b, duplicates.VerdictSame)
	if err := j.a.Release(j.ctx, j.lease); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if sum, err := j.rec.Pass(j.ctx, j.kg.ID); err != nil || sum.Recomputed != 0 || sum.Waiting == 0 {
			t.Fatalf("while no run of a decision can start: %+v, %v", sum, err)
		}
	}
	rows, err := j.rec.Decisions.Rows(j.ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("the rows: %+v %v", rows, err)
	}
	if settle, err := j.rec.Scope(j.ctx, j.kg.ID, int64(rows[0].Set)-1); err != nil || settle != nil {
		t.Fatalf("a run of older definitions took the range: %v", err)
	}
	settle, err := j.rec.Scope(j.ctx, j.kg.ID, int64(rows[0].Set))
	if err != nil || settle == nil {
		t.Fatalf("the run of a collection takes the range: %v", err)
	}
	if err := settle(j.ctx); err != nil {
		t.Fatal(err)
	}
	if settle, err = j.rec.Scope(j.ctx, j.kg.ID, int64(rows[0].Set)); err != nil || settle != nil {
		t.Fatalf("the range is still to do: %v", err)
	}
}

// keyLedger is a memory ledger whose index of keys says one object holds any key.
type keyLedger struct {
	*duplicates.MemLedger
	holder string
}

func (l *keyLedger) KeyHolders(context.Context, graph.KGID, int, []string) ([]string, error) {
	return []string{l.holder}, nil
}

// [REQ-2028]
// A row of same names an object the KG does not have, and its keys find the object that a row of different holds that id apart from: the id does not mean that object, and
// nothing is merged. Without the row of different the keys are followed.
func TestKeysDoNotFindTheObjectADecisionHoldsAnIDApartFrom(t *testing.T) {
	const ghost = "obj_ffffffffffffffffffffffffffffffff"
	for name, apart := range map[string]bool{"held apart": true, "not held apart": false} {
		j, a, b := newJobRig(t)
		j.rec.Ledger, j.rec.KeyHash = &keyLedger{MemLedger: j.ledger, holder: a.String()}, func(_, value string) (string, bool) { return value, true }
		row := func(id, verdict string, keys ...duplicates.ExceptionKey) duplicates.Decision {
			pair := []string{min(id, ghost), max(id, ghost)}
			return duplicates.Decision{TypeID: j.typeID, TypeName: "PhysicalServer", Set: 7, Row: duplicates.ExceptionRow{Pair: pair, Verdict: verdict, Survivor: id, Reason: "synthetic", Keys: keys}}
		}
		rows := []duplicates.Decision{row(b.String(), duplicates.VerdictSame, duplicates.ExceptionKey{Object: ghost, Scheme: "pr.example", Value: "v1"})}
		if apart {
			rows = append(rows, row(a.String(), duplicates.VerdictDifferent))
		}
		j.rows.Set(rows...)
		if err := j.a.Release(j.ctx, j.lease); err != nil {
			t.Fatal(err)
		}
		sum, err := j.rec.Pass(j.ctx, j.kg.ID)
		want := 1
		if apart {
			want = 0
		}
		if err != nil || sum.Merged != want {
			t.Fatalf("%s: %+v %v", name, sum, err)
		}
	}
}
