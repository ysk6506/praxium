package duplicates_test

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
)

// busyLedger is a memory ledger beside a run that computes or not.
type busyLedger struct {
	*duplicates.MemLedger
	busy bool
}

func (l *busyLedger) Computing(context.Context, graph.KGID) (bool, error) { return l.busy, nil }

// [REQ-2027]
// The range of a merge is computed again only when no run is computing: such a run may have looked at the KG before the merge, and what it applies has to be in the range.
func TestTheRangeOfAMergeWaitsForARunThatIsComputing(t *testing.T) {
	j, a, b := newJobRig(t)
	ledger := &busyLedger{MemLedger: j.ledger, busy: true}
	ran := 0
	j.rec.Ledger, j.rec.Recompute = ledger, func(context.Context, graph.KGID) (bool, error) { ran++; return true, nil }
	j.decide(a, b, duplicates.VerdictSame)
	if err := j.a.Release(j.ctx, j.lease); err != nil {
		t.Fatal(err)
	}
	sum, err := j.rec.Pass(j.ctx, j.kg.ID)
	if err != nil || sum.Merged != 1 || sum.Waiting != 1 || ran != 0 {
		t.Fatalf("while a run computes: %+v, ran %d, %v", sum, ran, err)
	}
	ledger.busy = false
	if sum, err = j.rec.Pass(j.ctx, j.kg.ID); err != nil || sum.Recomputed != 1 || ran != 1 {
		t.Fatalf("once no run computes: %+v, ran %d, %v", sum, ran, err)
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
