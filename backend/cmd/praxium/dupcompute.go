package main

import (
	"context"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgduplicates"
)

// The job of the decisions (ADR-0266 decision 6). A decision of the definitions is an input of the computation of the KG: the job writes nothing to the KG. It makes the
// candidates follow the rows, marks as applying the pairs whose row the KG was not computed under, and asks for the run that computes them, which waits its turn like
// any run and writes what came of each.

// dupRetry is how long the job waits before it asks again for a run of the same pairs, at first: each time after that it waits twice as long, up to dupEvery.
const dupRetry = time.Second

// dupAsked is what the job asked a run for: the pairs, and when it may ask for them again.
type dupAsked struct {
	due   string
	next  time.Time
	delay time.Duration
	timer *time.Timer
}

// setRecompute is given by the service of the runs: the run that computes again what changed decisions are about, and whether a KG has anything to compute from.
func (o *dupDesk) setRecompute(recompute, collected func(context.Context, graph.KGID) (bool, error)) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.recompute, o.collected = recompute, collected
}

func (o *dupDesk) runsOf() (recompute, collected func(context.Context, graph.KGID) (bool, error)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.recompute, o.collected
}

// setUpgrade is given by the service of the runs: whether a KG has still to be computed whole because it was upgraded.
func (o *dupDesk) setUpgrade(pending func(context.Context, graph.KGID) (bool, error)) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.upgrade = pending
}

// computeUpgrade asks for the run that computes whole a KG that was upgraded and has not been computed since (ADR-0266 decision 6), with or without decisions.
// pending says that the KG is still to be computed: the job looks at it again later.
func (o *dupDesk) computeUpgrade(ctx context.Context, kg graph.KGID) (pending bool, err error) {
	o.mu.Lock()
	upgrade, recompute := o.upgrade, o.recompute
	o.mu.Unlock()
	if upgrade == nil {
		return false, nil
	}
	if pending, err = upgrade(ctx, kg); err != nil || !pending {
		return false, err
	}
	if !o.mayAsk(kg, []pgduplicates.DecidedPair{{A: "upgrade"}}) {
		return true, nil
	}
	done, err := recompute(ctx, kg)
	if err != nil {
		return true, err
	}
	if done {
		if pending, err = upgrade(ctx, kg); err != nil || !pending {
			return false, err
		}
	}
	o.askLater(kg)
	return true, nil
}

// applyDecisions is the job for one KG. It runs beside the scan: a candidate the scan keeps after its pair was decided keeps the decided state.
func (o *dupDesk) applyDecisions(ctx context.Context, kg graph.KGID) {
	recompute, _ := o.runsOf()
	if recompute != nil {
		// the computation after an upgrade computes the decisions as well
		if pending, err := o.computeUpgrade(ctx, kg); err != nil {
			o.fail(kg, err)
			return
		} else if pending {
			return
		}
	}
	if o.head == nil || recompute == nil {
		o.log.Debug("the decisions about duplicates are not applied: the server has no definitions or does not ingest from sources", slog.String("kg", kg.String()))
		return
	}
	err := o.computeDecisions(ctx, kg)
	if err == nil {
		err = o.tellApplied(ctx, kg)
	}
	if err != nil {
		o.fail(kg, err)
	}
}

// computeDecisions makes the candidates follow the rows and asks for the run that computes the pairs that are due.
func (o *dupDesk) computeDecisions(ctx context.Context, kg graph.KGID) error {
	set, rows, err := o.head.Rows(ctx)
	if err != nil {
		return err
	}
	if err := duplicates.Mirror(ctx, o.Store, kg, rows); err != nil {
		return err
	}
	due, err := o.markDue(ctx, kg, set, rows)
	if err != nil || len(due) == 0 || !o.mayAsk(kg, due) {
		return err
	}
	recompute, _ := o.runsOf()
	done, err := recompute(ctx, kg)
	if err != nil {
		return err
	}
	if done {
		if due, err = o.markDue(ctx, kg, set, rows); err != nil {
			return err
		}
	}
	if !done || len(due) > 0 {
		o.askLater(kg) // the run waits its turn, or did not succeed
	}
	return nil
}

// markDue marks as applying the pairs the KG was not computed under, and gives what a run has to compute. A KG with nothing collected has nothing to compute from.
func (o *dupDesk) markDue(ctx context.Context, kg graph.KGID, set int, rows []duplicates.Decision) ([]pgduplicates.DecidedPair, error) {
	_, collected := o.runsOf()
	if collected == nil || set == 0 {
		return nil, nil
	}
	if has, err := collected(ctx, kg); err != nil || !has {
		return nil, err
	}
	pairs, by := make([]pgduplicates.DecidedPair, 0, len(rows)), map[[2]string]duplicates.Decision{}
	for _, d := range rows {
		if len(d.Row.Pair) != 2 {
			continue
		}
		a, b := min(d.Row.Pair[0], d.Row.Pair[1]), max(d.Row.Pair[0], d.Row.Pair[1])
		pairs, by[[2]string{a, b}] = append(pairs, pgduplicates.DecidedPair{TypeID: d.TypeID, A: a, B: b, Hash: d.Row.Hash()}), d
	}
	due, err := o.Store.MarkDue(ctx, kg, int64(set), pairs)
	if err != nil {
		return nil, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, p := range due {
		if d, ok := by[[2]string{p.A, p.B}]; ok {
			if o.marked[kg.String()] == nil {
				o.marked[kg.String()] = map[[2]string]duplicates.Decision{}
			}
			o.marked[kg.String()][[2]string{p.A, p.B}] = d
		}
	}
	return due, nil
}

// mayAsk says whether a run may be asked for these pairs now. The same pairs are not asked for again and again at once (a run that does not succeed ends, which wakes
// the job): they are looked at again when their time has come.
func (o *dupDesk) mayAsk(kg graph.KGID, due []pgduplicates.DecidedPair) bool {
	var b strings.Builder
	for _, p := range due {
		b.WriteString(p.A + " " + p.B + " " + p.Hash + "\n")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	now, last := o.clock.Now(), o.asked[kg.String()]
	if last == nil || last.due != b.String() {
		o.asked[kg.String()] = &dupAsked{due: b.String(), delay: dupRetry, next: now}
		return true
	}
	if now.Before(last.next) {
		o.wakeAt(kg, last, last.next.Sub(now))
		return false
	}
	return true
}

// askLater sets when the pairs of the last ask may be asked for again.
func (o *dupDesk) askLater(kg graph.KGID) {
	o.mu.Lock()
	defer o.mu.Unlock()
	last := o.asked[kg.String()]
	if last == nil {
		return
	}
	last.next = o.clock.Now().Add(last.delay)
	o.wakeAt(kg, last, last.delay)
	last.delay = min(2*last.delay, dupEvery)
}

// wakeAt has the job look at the KG again after d; the caller holds the lock.
func (o *dupDesk) wakeAt(kg graph.KGID, last *dupAsked, d time.Duration) {
	if last.timer != nil {
		last.timer.Stop()
	}
	last.timer = time.AfterFunc(d, func() { o.applySoon(kg) })
}

// applySoon asks for the decisions of a KG to be looked at.
func (o *dupDesk) applySoon(kg graph.KGID) {
	o.mu.Lock()
	o.toApply[kg.String()] = kg
	o.mu.Unlock()
	nudge(o.applyWake)
}

// tellApplied writes the audit line of each row the job marked whose computation is done.
func (o *dupDesk) tellApplied(ctx context.Context, kg graph.KGID) error {
	o.mu.Lock()
	n := len(o.marked[kg.String()])
	o.mu.Unlock()
	if n == 0 {
		return nil
	}
	results, err := o.Store.Results(ctx, kg)
	if err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for pair, d := range o.marked[kg.String()] {
		r, ok := results[pair]
		if ok && r.Hash != d.Row.Hash() {
			continue
		}
		delete(o.marked[kg.String()], pair)
		if ok && r.State == duplicates.ApplyApplied {
			o.log.Info("audit", "audit", true, "event", "duplicate_decision_applied", "actor", "system", "actor_kind", "system", "kg", kg.String(), "definition_set", d.Set,
				"pair", d.Row.Pair, "verdict", d.Row.Verdict, "reason_length", utf8.RuneCountInString(d.Row.Reason))
		}
	}
	return nil
}

// definitionsMerged is told that the head of the definitions moved: the pairs whose rows changed are marked as applying at once, so that no read shows a decision that
// changed as applied, and the decisions of every KG are looked at soon.
func (o *dupDesk) definitionsMerged() {
	if o == nil || o.head == nil {
		return
	}
	ctx, cancel := context.WithTimeout(o.base, time.Minute)
	defer cancel()
	kgs, err := o.kgs.ListKGs(ctx)
	if err != nil {
		return
	}
	set, rows, err := o.head.Rows(ctx)
	for _, kg := range kgs {
		if err == nil {
			if _, failed := o.markDue(ctx, kg.ID, set, rows); failed != nil {
				o.fail(kg.ID, failed)
			}
		}
		o.scanSoon(kg.ID)
	}
}
