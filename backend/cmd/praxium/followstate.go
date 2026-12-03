package main

import (
	"context"
	"errors"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// What the followings of a server learned (ADR-0162): the mark of the head whose set it holds, so that the next following reads the mark
// and not the head; the mark of a head it did not hold for a reason the file alone decides, so that a broken file is not read every
// period; the KGs it left as they are; and what the status and the health say.

// followState is what the followings of a server learned.
type followState struct {
	// settled is the mark of the head whose set the server holds; refused is the mark of a head the following did not hold for a reason
	// its file alone decides (the set cannot be put together, a KG is not an addition), and refusal and refusalErr what came of it.
	settled, refused string
	refusal          followResult
	refusalErr       error
	// skips counts the followings in a row that did not read the head because its mark was settled or refused.
	skips int
	// left are the KGs the last following, and the tries since, left as they are, with what was done with them.
	left map[graph.KGID]kgFollowed
	// head is the set the last following read (none: it read none it could put together); failure says why the server does not hold it
	// (nil when it does); at is when the last following ended.
	head    followResult
	hasHead bool
	failure error
	at      time.Time
}

// errKGsNotAdded is the failure of a following that kept the set the server holds because a KG of the store is not an addition, or could
// not be added to.
var errKGsNotAdded = errors.New("a KG could not be brought to the set")

// note keeps what one following came to, with the mark of the head it read before.
func (f *following) note(mark string, out followResult, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := &f.st
	if f.clock != nil {
		st.at = f.clock.Now()
	}
	st.refused, st.refusal, st.refusalErr = "", followResult{}, nil
	var he *heldError
	switch {
	case err != nil:
		st.hasHead, st.failure = false, err
		if errors.As(err, &he) && mark != "" {
			st.refused, st.refusalErr = mark, err
		}
		return
	case out.swapped || len(out.kgs) == 0 && out.failed == nil:
		st.settled, st.failure = mark, nil
	default:
		st.failure = kernel.Wrap(kernel.CodeConflict, errors.Join(errKGsNotAdded, out.failed), "the server keeps the set it holds")
		if out.failed == nil && mark != "" {
			st.refused, st.refusal = mark, out
		}
	}
	st.head, st.hasHead = out, true
	if out.swapped {
		st.left = leftKGs(out.kgs)
	}
}

// leftKGs are the KGs a following did not bring to its set, by id.
func leftKGs(kgs []kgFollowed) map[graph.KGID]kgFollowed {
	out := map[graph.KGID]kgFollowed{}
	for _, k := range kgs {
		if !k.moved && !k.adjusted {
			out[k.kg] = k
		}
	}
	return out
}

// unchanged answers a following whose head has the mark of the set the server holds, or of a head it refused, without reading the head:
// it tries the KGs it left once more, or gives the refusal again. Once in markSafetyEvery such followings, and for a forced one, it does
// not answer (ok false) and the head is read.
func (f *following) unchanged(ctx context.Context, mark string, force bool) (out followResult, err error, ok bool) {
	if force || mark == "" {
		return followResult{}, nil, false
	}
	f.mu.Lock()
	st := &f.st
	if st.skips+1 >= markSafetyEvery || (mark != st.settled && mark != st.refused) {
		st.skips = 0
		f.mu.Unlock()
		return followResult{}, nil, false
	}
	st.skips++
	settled, refusal, refusalErr := mark == st.settled, st.refusal, st.refusalErr
	f.mu.Unlock()
	if !settled {
		return refusal, refusalErr, true
	}
	return f.retryLeft(ctx, f.h.now()), nil, true
}

// retryLeft tries once more the KGs the followings left that may move now (ADR-0162): one whose lease a run held, or that a run of
// another set read, moves once the run is over; one that a failure left is tried again. A KG left for a reason that stays (the server is
// behind it, its shape is not an addition) is not tried until the head changes.
func (f *following) retryLeft(ctx context.Context, cur *held) followResult {
	out := followResult{setNo: cur.setNo, setHash: cur.setHash}
	if f.pg == nil {
		return out
	}
	f.mu.Lock()
	var todo []graph.KGID
	for _, id := range sortedKGs(f.st.left) {
		if k := f.st.left[id]; mayMoveLater(k) {
			todo = append(todo, id)
		}
	}
	f.mu.Unlock()
	for _, id := range todo {
		r, did := f.pg.settleOne(ctx, cur, id)
		f.mu.Lock()
		if did && !r.moved {
			f.st.left[id] = r
		} else {
			delete(f.st.left, id)
		}
		f.mu.Unlock()
		if did {
			out.kgs = append(out.kgs, r)
		}
	}
	return out
}

// mayMoveLater says whether a KG that was left may move without a change of the head: it waited for a lease or a run, or a failure left it.
func mayMoveLater(k kgFollowed) bool {
	return !k.notAdditive && (k.code == "" || k.code == pgstore.ReasonFollowPending)
}

// state is a copy of what the followings learned, for the status and the health.
func (f *following) state() followState {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.st
	st.left = make(map[graph.KGID]kgFollowed, len(f.st.left))
	for id, k := range f.st.left {
		st.left[id] = k
	}
	return st
}
