package ingestsvc

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

func testKG(t *testing.T) graph.KGID {
	t.Helper()
	id, err := kernel.ParseID[graph.KGKind]("kg-00000000000000a1")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// [REQ-1302]
// The source of a run that failed waits before its next run, twice as long for every failure in a row up to a minute, and a run that succeeds ends the wait.
func TestWdwFailuresMakeASourceWaitLongerEachTime(t *testing.T) {
	var b streamBackoff
	k := streamKey{"kg_a", "src_a"}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if b.waiting(k, now) {
		t.Fatal("a source that did not fail does not wait")
	}
	var waits []time.Duration
	for range 8 {
		b.fail(k, now, 2*time.Second)
		w := b.by[k].until.Sub(now)
		waits = append(waits, w)
		if !b.waiting(k, now) || b.waiting(k, now.Add(w)) {
			t.Fatalf("the wait is the time it says: %s", w)
		}
	}
	want := []time.Duration{2, 4, 8, 16, 32, 60, 60, 60}
	for i, w := range waits {
		if w != want[i]*time.Second {
			t.Fatalf("the waits of eight failures in a row: %v", waits)
		}
	}
	if b.waiting(streamKey{"kg_a", "src_b"}, now) {
		t.Fatal("another source does not wait")
	}
	b.ok(k)
	if b.waiting(k, now) {
		t.Fatal("a run that succeeded ends the wait")
	}
}

// [REQ-1301]
// The counts of a minute are told when the minute is over, and the ones of the minute the clock is in are kept until it is, or until the service closes.
func TestWdwTheCountsOfAMinuteAreToldWhenItIsOver(t *testing.T) {
	var c streamStats
	at := time.Date(2030, 1, 1, 10, 7, 30, 0, time.UTC)
	c.failed(testKG(t), "src_a", at)
	if got := c.take(at.Add(10*time.Second), false); len(got) != 0 {
		t.Fatalf("the minute is not over: %+v", got)
	}
	got := c.take(at.Add(31*time.Second), false)
	if len(got) != 1 || got[0].Failed != 1 || !got[0].Minute.Equal(time.Date(2030, 1, 1, 10, 7, 0, 0, time.UTC)) {
		t.Fatalf("the minute that is over: %+v", got)
	}
	c.failed(testKG(t), "src_a", at)
	if got := c.take(at, true); len(got) != 1 {
		t.Fatalf("a service that closes tells them all: %+v", got)
	}
}
