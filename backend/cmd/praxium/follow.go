package main

import (
	"context"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The following of the head of the definitions (ADR-0142 decision 15, ADR-0152). It is one function, run once at a time; a call that
// comes while one runs takes the result of that one. Its steps: (가) a head that is the set held is the end; (나) the set is read, put
// together and checked; (다) every KG's physical shape is added to (the store's adjustment at the start, ADR-0149 decision 11); (라)
// the bundle is swapped; (마) the KGs whose shape holds the model and whose lease is free move to the set. In this change only the start
// of the server calls it; the period, the request of REST and a refused write call it in the steps after (ADR-0142 steps 6 and 7).

// following follows the head for one server.
type following struct {
	h *holder
	// read reads the head and puts its bundle together ((나)).
	read func(ctx context.Context) (*held, error)
	// kgs is the part of the store that has a physical shape; nil for a store that has none (memory, file), whose KGs take no step.
	kgs kgFollower
	// pg is the PostgreSQL store's (kgs), which a run also brings its KG to its set with (ADR-0156); nil for another store.
	pg *pgFollow

	mu       sync.Mutex
	inflight *followCall
}

// followCall is one following that runs, which the calls that come meanwhile wait for; waiting is how many do (under the mutex).
type followCall struct {
	done    chan struct{}
	out     followResult
	err     error
	waiting int
}

// followResult is what one following did: the set it read, whether the bundle was swapped, what became of each KG, and the failures of
// KGs that could not be added to.
type followResult struct {
	setNo   int64
	setHash kernel.Hash
	swapped bool
	kgs     []kgFollowed
	failed  error
}

// kgFollowed is what a following did with one KG: its shape was added to (adjusted), its definitions were moved (moved), or it was left
// as it is for a reason. notAdditive says the difference was not an addition: a following that is not the start keeps the bundle then
// (all or nothing).
type kgFollowed struct {
	kg          graph.KGID
	adjusted    bool
	moved       bool
	reason      string
	notAdditive bool
	// code is the reason of the store a KG was left for (pgstore.MismatchReason), or "" for another error.
	code string
}

// kgFollower is the part of a store that has a physical shape: addShapes adds the model of next to the shape of every KG ((다)), and
// moveDefinitions moves the KGs that were not left to the set of next when their lease is free ((마)).
type kgFollower interface {
	addShapes(ctx context.Context, next *held) ([]kgFollowed, error)
	moveDefinitions(ctx context.Context, next *held, left map[graph.KGID]bool) []kgFollowed
}

// follow follows the head once, or takes the result of the following that runs. atStart is the start of the server: nothing is held
// yet, so a KG that cannot be added to is left with its reason and the bundle is held all the same (ADR-0149 decision 11); later, such
// a KG keeps the bundle the server holds. An error is a set that could not be read or put together; the bundle is kept then.
func (f *following) follow(ctx context.Context, atStart bool) (followResult, error) {
	f.mu.Lock()
	if c := f.inflight; c != nil {
		c.waiting++
		f.mu.Unlock()
		select {
		case <-c.done:
			return c.out, c.err
		case <-ctx.Done():
			return followResult{}, ctx.Err()
		}
	}
	c := &followCall{done: make(chan struct{})}
	f.inflight = c
	f.mu.Unlock()
	c.out, c.err = f.followOnce(ctx, atStart)
	f.mu.Lock()
	f.inflight = nil
	f.mu.Unlock()
	close(c.done)
	return c.out, c.err
}

// followOnce is the steps of one following.
func (f *following) followOnce(ctx context.Context, atStart bool) (followResult, error) {
	next, err := f.read(ctx)
	if err != nil {
		return followResult{}, err
	}
	out := followResult{setNo: next.setNo, setHash: next.setHash}
	if cur := f.h.now(); cur != nil && cur.setNo == next.setNo && cur.setHash == next.setHash {
		return out, nil
	}
	if f.kgs != nil {
		f.h.staged.Store(next)
		out.kgs, out.failed = f.kgs.addShapes(ctx, next)
		f.h.staged.Store(nil)
		if !atStart && (out.failed != nil || anyNotAdditive(out.kgs)) {
			return out, nil
		}
	}
	f.h.cur.Store(next)
	out.swapped = true
	if f.kgs != nil {
		out.kgs = append(out.kgs, f.kgs.moveDefinitions(ctx, next, leftOf(out.kgs))...)
	}
	return out, nil
}

// anyNotAdditive says whether a KG's difference was not an addition.
func anyNotAdditive(kgs []kgFollowed) bool {
	for _, k := range kgs {
		if k.notAdditive {
			return true
		}
	}
	return false
}

// leftOf are the KGs that the physical addition left with a reason: they are not moved.
func leftOf(kgs []kgFollowed) map[graph.KGID]bool {
	out := map[graph.KGID]bool{}
	for _, k := range kgs {
		if !k.adjusted {
			out[k.kg] = true
		}
	}
	return out
}
