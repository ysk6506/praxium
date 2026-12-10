package main

import (
	"context"
	"sort"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The following of the head of the definitions (ADR-0142 decision 15, ADR-0152, ADR-0162). It is one function, run once at a time. Its
// steps: (가) a head whose mark is the one of the set held, or a head that is the set held, is the end; (나) the set is read, put together
// and checked; (다) every KG's physical shape is added to (the store's adjustment at the start, ADR-0149 decision 11); (라) the bundle is
// swapped; (마) the KGs whose shape holds the model and whose lease is free move to the set. It is called when the server starts, when a
// run starts (ADR-0156), every period and by a reload asked over REST (ADR-0162). A following whose head has the mark of the set held tries
// the KGs it left once more instead, so that a KG left while a run held its lease moves once the run is over.

// markSafetyEvery is how many followings in a row skip a head whose mark did not change before one reads it all the same (ADR-0162): a
// file system whose times are coarse can give a file that was replaced the mark of the one before.
const markSafetyEvery = 60

// following follows the head for one server.
type following struct {
	h *holder
	// read reads the head and puts its bundle together ((나)).
	read func(ctx context.Context) (*held, error)
	// mark reads the mark of the head without reading the head (ADR-0162); nil reads the head every time.
	mark func(ctx context.Context) (string, error)
	// kgs is the part of the store that has a physical shape; nil for a store that has none (memory, file), whose KGs take no step.
	kgs kgFollower
	// pg is the PostgreSQL store's (kgs), which a run also brings its KG to its set with (ADR-0156); nil for another store.
	pg *pgFollow
	// clock times the followings for the status; nil keeps no time.
	clock kernel.Clock
	// afterSwap is called, without waiting, after a following swapped the bundle: the saved queries are checked again with the model it holds
	// (ADR-0186). It is set before the server answers; nil does nothing.
	afterSwap func()

	mu       sync.Mutex
	inflight *followCall
	// next is the following that the calls which came while one ran wait for (followAfter).
	next *followCall
	// st is what the followings learned: the following that runs writes it under mu, and the status reads it.
	st followState
}

// followCall is one following that runs, which the calls that come meanwhile wait for; waiting is how many do (under the mutex). force
// reads the head even when its mark is the one of the set held; it is set before the following runs.
type followCall struct {
	done    chan struct{}
	out     followResult
	err     error
	waiting int
	force   bool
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
// a KG keeps the bundle the server holds. An error is a set that could not be read or put together; the bundle is kept then. The period
// calls it: any following that runs is as good as its own.
func (f *following) follow(ctx context.Context, atStart bool) (followResult, error) {
	f.mu.Lock()
	if c := f.inflight; c != nil {
		c.waiting++
		f.mu.Unlock()
		return awaitFollowing(ctx, c)
	}
	c := f.begin(false)
	f.mu.Unlock()
	return f.run(ctx, c, atStart)
}

// followAfter follows the head for a caller that must see a head read after it came (ADR-0162): a run that starts (its source may have
// been imported just before) and a reload. When no following runs it runs one; else it waits for that one and takes the next following,
// which the first of the callers that waited runs (or a call that finds none running, a period included) and every call that came
// meanwhile shares. So there is still one following at a time, and a burst of calls makes two at most. force reads the head even when
// its mark is the one of the set held.
func (f *following) followAfter(ctx context.Context, force bool) (followResult, error) {
	f.mu.Lock()
	c := f.inflight
	if c == nil {
		c = f.begin(force)
		f.mu.Unlock()
		return f.run(ctx, c, false)
	}
	n := f.next
	if n == nil {
		n = &followCall{done: make(chan struct{})}
		f.next = n
	}
	n.force = n.force || force
	n.waiting++
	f.mu.Unlock()
	select {
	case <-c.done:
	case <-ctx.Done():
		return followResult{}, ctx.Err()
	}
	f.mu.Lock()
	if f.inflight == nil && f.next == n {
		f.next, f.inflight = nil, n
		f.mu.Unlock()
		return f.run(ctx, n, false)
	}
	f.mu.Unlock()
	return awaitFollowing(ctx, n)
}

// begin makes the following that runs now (under the mutex): the next one that calls wait for, when there is one.
func (f *following) begin(force bool) *followCall {
	c := f.next
	if c == nil {
		c = &followCall{done: make(chan struct{})}
	}
	c.force = c.force || force
	f.next, f.inflight = nil, c
	return c
}

// run runs the following of the call and gives its result to the calls that wait for it.
func (f *following) run(ctx context.Context, c *followCall, atStart bool) (followResult, error) {
	c.out, c.err = f.followOnce(ctx, c, atStart)
	f.mu.Lock()
	f.inflight = nil
	f.mu.Unlock()
	close(c.done)
	return c.out, c.err
}

// awaitFollowing takes the result of a following that runs, unless the caller stops waiting first.
func awaitFollowing(ctx context.Context, c *followCall) (followResult, error) {
	select {
	case <-c.done:
		return c.out, c.err
	case <-ctx.Done():
		return followResult{}, ctx.Err()
	}
}

// followOnce is the steps of one following.
func (f *following) followOnce(ctx context.Context, c *followCall, atStart bool) (followResult, error) {
	f.mu.Lock()
	force := c.force
	f.mu.Unlock()
	mark := f.headMark(ctx)
	if out, err, ok := f.unchanged(ctx, mark, force); ok {
		return out, err
	}
	next, err := f.read(ctx)
	if err != nil {
		f.note(mark, followResult{}, err)
		return followResult{}, err
	}
	out := followResult{setNo: next.setNo, setHash: next.setHash}
	if cur := f.h.now(); cur != nil && cur.setNo == next.setNo && cur.setHash == next.setHash {
		f.note(mark, out, nil)
		return out, nil
	}
	if f.kgs != nil {
		f.h.staged.Store(next)
		f.forgetAccesses() // the shapes are judged by the model of the set being followed, not by what was kept before
		out.kgs, out.failed = f.kgs.addShapes(ctx, next)
		f.h.staged.Store(nil)
		f.forgetAccesses()
		if !atStart && (out.failed != nil || anyNotAdditive(out.kgs)) {
			f.note(mark, out, nil)
			return out, nil
		}
	}
	f.h.cur.Store(next)
	f.forgetAccesses()
	out.swapped = true
	if f.kgs != nil {
		out.kgs = append(out.kgs, f.kgs.moveDefinitions(ctx, next, leftOf(out.kgs))...)
	}
	f.note(mark, out, nil)
	if f.afterSwap != nil {
		f.afterSwap()
	}
	return out, nil
}

// addAfterSwap adds a call after afterSwap's own; it is set before the server answers, like afterSwap.
func (f *following) addAfterSwap(next func()) {
	prev := f.afterSwap
	f.afterSwap = func() {
		if prev != nil {
			prev()
		}
		next()
	}
}

// headMark is the mark of the head now, or "" when there is none to read (the head is then read every time).
func (f *following) headMark(ctx context.Context) string {
	if f.mark == nil {
		return ""
	}
	mark, err := f.mark(ctx)
	if err != nil {
		return ""
	}
	return mark
}

// forgetAccesses makes the store judge every KG again by the model its provider gives now (ADR-0162).
func (f *following) forgetAccesses() {
	if f.pg != nil {
		f.pg.st.ForgetAccesses()
	}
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

// sortedKGs are the ids of the KGs in their order, for a work that goes over them.
func sortedKGs(kgs map[graph.KGID]kgFollowed) []graph.KGID {
	out := make([]graph.KGID, 0, len(kgs))
	for id := range kgs {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}
