package observe_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The watch over the metrics (ADR-0224, REQ-1317): the points are not pushed, a series that moved by more than the threshold is told, at most once in a period for
// a KG, and the first value of a series tells nothing. Every name here starts with watch.

type watchTold struct {
	kg        string
	series    []observe.SeriesRef
	truncated bool
}

type watchRig struct {
	w      *observe.Watch
	now    time.Time
	told   []watchTold
	timers []func()
	waits  []time.Duration
}

func watchNew(t *testing.T, threshold float64, every time.Duration, maxSeries int) *watchRig {
	t.Helper()
	r := &watchRig{now: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}
	r.w = observe.NewWatch(observe.WatchConfig{Threshold: threshold, Every: every, MaxSeries: maxSeries,
		Now: func() time.Time { return r.now },
		After: func(d time.Duration, f func()) func() {
			r.waits = append(r.waits, d)
			r.timers = append(r.timers, f)
			return func() {}
		},
		Emit: func(kg string, series []observe.SeriesRef, truncated bool) {
			r.told = append(r.told, watchTold{kg, series, truncated})
		}})
	return r
}

// fire runs the timers that were set, as the clock would after their time.
func (r *watchRig) fire() {
	timers := r.timers
	r.timers = nil
	for _, f := range timers {
		f()
	}
}

func sig(kg, id string, value float64) observe.Signal {
	return observe.Signal{KG: kg, Kind: observe.ResAttribute, ID: id, Metric: observe.MAttributeFill, Value: value}
}

// [REQ-1317]
// The first value of a series is only the value it is told at; a change under the threshold tells nothing; one over it tells the series once, and the value it
// was told at is then the new one.
func TestWatchTellsOnlyWhatMovedByMoreThanTheThreshold(t *testing.T) {
	r := watchNew(t, 0.2, 15*time.Second, 0)
	r.w.See([]observe.Signal{sig("kg", "Rack.name", 0.9)})
	r.fire()
	if len(r.told) != 0 {
		t.Fatalf("the first value told %v", r.told)
	}
	r.w.See([]observe.Signal{sig("kg", "Rack.name", 0.85)}) // 5.5 percent of 0.9... counted over max(|told|, 1): 0.05
	r.fire()
	if len(r.told) != 0 {
		t.Fatalf("a small change told %v", r.told)
	}
	r.w.See([]observe.Signal{sig("kg", "Rack.name", 0.5)})
	r.fire()
	if len(r.told) != 1 || len(r.told[0].series) != 1 || r.told[0].series[0].ID != "Rack.name" || r.told[0].kg != "kg" {
		t.Fatalf("a change over the threshold told %v", r.told)
	}
	r.now = r.now.Add(time.Minute)
	r.w.See([]observe.Signal{sig("kg", "Rack.name", 0.45)}) // from the value it was told at (0.5), not from the first
	r.fire()
	if len(r.told) != 1 {
		t.Errorf("a change from the value told at that is under the threshold told again: %v", r.told)
	}
}

// [REQ-1317]
// A count is judged by its share (over the larger of the value and one): 100 to 130 moved, 100 to 110 did not.
func TestWatchJudgesACountByItsShare(t *testing.T) {
	r := watchNew(t, 0.2, time.Second, 0)
	rows := func(id string, v float64) observe.Signal {
		return observe.Signal{KG: "kg", Kind: observe.ResDataset, ID: id, Metric: observe.MRecordsReceived, Value: v}
	}
	r.w.See([]observe.Signal{rows("a", 100), rows("b", 100)})
	r.w.See([]observe.Signal{rows("a", 110), rows("b", 130)})
	r.fire()
	if len(r.told) != 1 || len(r.told[0].series) != 1 || r.told[0].series[0].ID != "b" {
		t.Fatalf("told %v, want b alone", r.told)
	}
}

// [REQ-1317]
// A KG has at most one event in the period: what moves inside it waits and goes in one event, and an event is not made while the KG is quiet.
func TestWatchKeepsAtMostOneEventInThePeriodForAKG(t *testing.T) {
	r := watchNew(t, 0.2, 15*time.Second, 0)
	r.w.See([]observe.Signal{sig("kg", "a", 1), sig("kg", "b", 1), sig("other", "a", 1)})
	r.w.See([]observe.Signal{sig("kg", "a", 5)})
	r.fire()
	if len(r.told) != 1 {
		t.Fatalf("the first move: %v", r.told)
	}
	r.now = r.now.Add(5 * time.Second)
	r.w.See([]observe.Signal{sig("kg", "b", 5)})
	r.w.See([]observe.Signal{sig("kg", "a", 1)}) // moved again, still inside the period
	if len(r.waits) < 2 || r.waits[len(r.waits)-1] != 10*time.Second {
		t.Errorf("the wait for the rest of the period: %v", r.waits)
	}
	r.fire()
	if len(r.told) != 2 || len(r.told[1].series) != 2 {
		t.Fatalf("what moved inside the period goes in one event: %v", r.told)
	}
	r.w.See([]observe.Signal{sig("other", "a", 9)})
	r.fire()
	if len(r.told) != 3 || r.told[2].kg != "other" {
		t.Errorf("another KG has its own period: %v", r.told)
	}
	r.fire()
	if len(r.told) != 3 {
		t.Errorf("a quiet KG told: %v", r.told)
	}
}

// [REQ-1317]
// An event names at most MaxSeries series and says when more moved.
func TestWatchCutsTheListOfSeries(t *testing.T) {
	r := watchNew(t, 0.2, time.Second, 3)
	var first, second []observe.Signal
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("s%d", i)
		first, second = append(first, sig("kg", id, 1)), append(second, sig("kg", id, 9))
	}
	r.w.See(first)
	r.w.See(second)
	r.fire()
	if len(r.told) != 1 || len(r.told[0].series) != 3 || !r.told[0].truncated || r.told[0].series[0].ID != "s0" {
		t.Fatalf("told %v", r.told)
	}
}
