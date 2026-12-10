package observe

import (
	"context"
	"sort"
	"time"
)

// What is kept and for how long (ADR-0219). The rows of the observability grow with time (a point for each run, each evaluation and each measure of the
// quality) and with the KGs, so a store has to be able to forget: the rows of a KG that is gone, and the rows that are older than the time they are of use.

// Retention is how long each kind of row is kept.
type Retention struct {
	// Signals are the points of the runs and of the evaluations (the window of a run and of an evaluation).
	Signals time.Duration
	// Quality are the points of the quality of a KG at a change number (the window of a version), which two points are compared by: they are kept longer.
	Quality time.Duration
	// Judgements are the judgements of the objectives. An objective is judged over a period of up to 366 days (ParseSpan), so they are kept a little longer.
	Judgements time.Duration
	// Transitions are the changes of the state of the health, which the alerts read; one the alerts have not done is never forgotten.
	Transitions time.Duration
}

// DefaultRetention is what a server keeps. The numbers are assumptions (defaults.md): the signals of a run are of use to the health for weeks and to a person
// who looks back for a quarter; the objectives need a year.
var DefaultRetention = Retention{Signals: 90 * 24 * time.Hour, Quality: 400 * 24 * time.Hour, Judgements: 400 * 24 * time.Hour, Transitions: 180 * 24 * time.Hour}

// Keeper is the part of a store that forgets (both stores of this unit have it). It works in batches that a transaction each holds, so that no call locks a
// table for long or runs into the time limit of a statement (ADR-0209).
type Keeper interface {
	// KGsKept gives the ids of the KGs the store holds a row of.
	KGsKept(ctx context.Context) ([]string, error)
	// ForgetKG removes every row of a KG, and says how many it removed. A call that is stopped (by the context) has removed what it had: it is called again.
	ForgetKG(ctx context.Context, kg string) (int64, error)
	// Prune removes the rows that are older than the retention says, from the oldest. A transition with a number above doneThrough is kept whatever its age
	// (the alerts have not done it). It stops after a number of batches, and more says that it may have left rows that are due.
	Prune(ctx context.Context, now time.Time, keep Retention, doneThrough int64) (removed int64, more bool, err error)
}

var _ Keeper = (*Mem)(nil)

// KGsKept implements Keeper.
func (m *Mem) KGsKept(context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	for k := range m.signals {
		seen[k.kg] = true
	}
	for kg := range m.health {
		seen[kg] = true
	}
	for _, t := range m.transitions {
		seen[t.KG] = true
	}
	for _, j := range m.judgements {
		seen[j.KG] = true
	}
	out := make([]string, 0, len(seen))
	for kg := range seen {
		out = append(out, kg)
	}
	sort.Strings(out)
	return out, nil
}

// ForgetKG implements Keeper.
func (m *Mem) ForgetKG(_ context.Context, kg string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for k := range m.signals {
		if k.kg == kg {
			delete(m.signals, k)
			n++
		}
	}
	n += int64(len(m.health[kg]))
	delete(m.health, kg)
	m.transitions = keepOnly(m.transitions, func(t Transition) bool { return t.KG != kg }, &n)
	m.judgements = keepOnly(m.judgements, func(j Judgement) bool { return j.KG != kg }, &n)
	return n, nil
}

func keepOnly[T any](list []T, keep func(T) bool, removed *int64) []T {
	out := list[:0]
	for _, x := range list {
		if keep(x) {
			out = append(out, x)
		} else {
			*removed++
		}
	}
	return out
}

// Prune implements Keeper.
func (m *Mem) Prune(_ context.Context, now time.Time, keep Retention, doneThrough int64) (int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for k, s := range m.signals {
		span := keep.Signals
		if s.Window == WindowVersion {
			span = keep.Quality
		}
		if span > 0 && s.At.Before(now.Add(-span)) {
			delete(m.signals, k)
			n++
		}
	}
	if keep.Transitions > 0 {
		m.transitions = keepOnly(m.transitions, func(t Transition) bool { return t.Seq > doneThrough || !t.At.Before(now.Add(-keep.Transitions)) }, &n)
	}
	if keep.Judgements > 0 {
		m.judgements = keepOnly(m.judgements, func(j Judgement) bool { return !j.At.Before(now.Add(-keep.Judgements)) }, &n)
	}
	return n, false, nil
}
