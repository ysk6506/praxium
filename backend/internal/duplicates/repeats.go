package duplicates

import (
	"context"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The bound on computing one range again (ADR-0265): a merge or a split is computed again when it was made, so the same one coming back to be computed under the same
// definitions, time after time, says that two writers of the record undo each other. The job then stops computing it and says so, instead of making run after run.

// maxRepeats is how many times one merge or split is computed again under one definition set.
const maxRepeats = 6

// RefusedRecomputeRepeated is the location of merge_refused when a range kept coming back to be computed.
const RefusedRecomputeRepeated = "recompute_repeated"

// Repeats counts how often each merge or split was computed again. The server keeps one for the life of the job; the zero value is ready.
type Repeats struct {
	mu   sync.Mutex
	done map[repeatKey]int
}

type repeatKey struct {
	kg                        graph.KGID
	set                       int
	survivor, absorbed, state string
}

// count adds one computing of each of the ranges, and says whether one of them has had all it may have.
func (p *Repeats) count(kg graph.KGID, set int, recs []MergeRecord) (spent bool) {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done == nil {
		p.done = map[repeatKey]int{}
	}
	for _, rec := range recs {
		k := repeatKey{kg: kg, set: set, survivor: rec.Survivor, absorbed: rec.Absorbed, state: rec.State}
		if p.done[k]++; p.done[k] > maxRepeats {
			spent = true
		}
	}
	return spent
}

// uncount takes back a computing that did not happen.
func (p *Repeats) uncount(kg graph.KGID, set int, recs []MergeRecord) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, rec := range recs {
		p.done[repeatKey{kg: kg, set: set, survivor: rec.Survivor, absorbed: rec.Absorbed, state: rec.State}]--
	}
}

// giveUp ends the ranges without computing them and says of the decisions about their objects that they are blocked.
func (r *Reconciler) giveUp(ctx context.Context, kg graph.KGID, rows []Decision, pending []MergeRecord, sum *Summary) error {
	if err := r.Ledger.Recomputed(ctx, kg, pending); err != nil {
		return err
	}
	ends := map[string]bool{}
	for _, rec := range pending {
		ends[rec.Survivor], ends[rec.Absorbed] = true, true
	}
	for _, d := range rows {
		if len(d.Row.Pair) == 2 && (ends[d.Row.Pair[0]] || ends[d.Row.Pair[1]]) {
			r.audit("identity_recompute_repeated", "kg", kg.String(), "definition_set", d.Set, "pair", d.Row.Pair, "times", maxRepeats)
			if err := r.refuse(ctx, kg, d, ProblemMergeRefused, RefusedRecomputeRepeated, sum); err != nil {
				return err
			}
		}
	}
	return nil
}
