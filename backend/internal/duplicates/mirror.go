package duplicates

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// Mirror makes the decided state of the candidates what the rows say and writes nothing to the KG: a pair with a row is decided as the row says, and a pair that was
// decided by a row that is gone is open again. The candidate store holds no decision of its own (ADR-0242 decision 3); what a decision does to the KG is computed by its
// runs (ADR-0266 decision 6).
func Mirror(ctx context.Context, cands Store, kg graph.KGID, rows []Decision) error {
	want := map[string]bool{}
	for _, d := range rows {
		a, b, err := pairIDs(d.Row)
		if err != nil {
			continue
		}
		want[CandidateID(d.TypeID, a, b)] = true
		old, err := cands.Decision(ctx, kg, d.TypeID, a, b)
		if err != nil {
			return err
		}
		if old == d.Row.Verdict {
			continue
		}
		if err := cands.Decide(ctx, kg, d.TypeID, a, b, d.Row.Verdict); err != nil {
			return err
		}
	}
	return reopenGone(ctx, cands, kg, want)
}

// pairIDs parses the two ids of a row.
func pairIDs(row ExceptionRow) (a, b graph.ObjectID, err error) {
	if len(row.Pair) != 2 {
		return a, b, kernel.Errorf(kernel.CodeInvalidValue, "a row has no pair")
	}
	if a, err = kernel.ParseID[graph.ObjectKind](row.Pair[0]); err != nil {
		return a, b, err
	}
	b, err = kernel.ParseID[graph.ObjectKind](row.Pair[1])
	return a, b, err
}

// reopenGone opens again the candidates a row decided that no row decides now. The pages go on from the place the one before ended at (the score and the id), as the list
// asks for, because a candidate that is opened again leaves the list the pages are cut from.
func reopenGone(ctx context.Context, cands Store, kg graph.KGID, want map[string]bool) error {
	var last *Candidate
	for {
		f, after := Filter{State: StateDecided}, ""
		if last != nil {
			score := last.Score
			f.AfterScore, after = &score, last.ID
		}
		page, err := cands.List(ctx, kg, f, after, 200)
		if err != nil {
			return err
		}
		for _, c := range page {
			if want[c.ID] {
				continue
			}
			if err := cands.Decide(ctx, kg, c.Type, c.A, c.B, ""); err != nil {
				return err
			}
		}
		if len(page) < 200 {
			return nil
		}
		last = &page[len(page)-1]
	}
}
