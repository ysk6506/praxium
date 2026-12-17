package main

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/events"
)

// The events of the chunks of an open run of a stream (REQ-1301, ADR-0228). Every name here starts with ech.

// [REQ-1301]
// A chunk tells the change of the KG and the objects it changed, with no run number (the run is gone); the open run that is closed tells its own event and not the
// changes again, which the chunks told as they were taken in.
func TestEchAChunkTellsItsChangesWithNoRunAndTheClosedRunTellsNone(t *testing.T) {
	r := eobNew(t)
	c := r.versioned(r.fx.World(1, 1, 3))
	c.Run = 0
	before := len(readAll(t, r.log))
	r.sink.chunk(c)
	got := readAll(t, r.log)[before:]
	kinds := map[string]int{}
	for _, ev := range got {
		kinds[ev.Kind]++
		if _, has := ev.Data["run_id"]; ev.Kind == events.KindObjectsChanged && has {
			t.Errorf("an event of the objects of a chunk names a run: %+v", ev)
		}
		if _, has := ev.Data["run_id"]; ev.Kind == events.KindKGChanged && has {
			t.Errorf("the change of the KG of a chunk is of no run: %+v", ev)
		}
	}
	if kinds[events.KindKGChanged] != 1 || kinds[events.KindObjectsChanged] == 0 {
		t.Fatalf("the events of a chunk: %v", kinds)
	}

	closed := c
	closed.Run, closed.Chunks = 9, 3
	before = len(readAll(t, r.log))
	r.sink.changed(closed)
	got = readAll(t, r.log)[before:]
	if len(got) != 1 || got[0].Kind != events.KindRunSucceeded || got[0].Data["run_id"] != "R-000009" {
		t.Fatalf("the closed run tells itself and no change of the KG: %+v", got)
	}
}
