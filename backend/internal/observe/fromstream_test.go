package observe_test

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The signals of a minute of a stream (REQ-1301, ADR-0228). Every name starts with osm.

// [REQ-1301]
// A minute of a stream leaves a point for each dataset that had events (received and applied), the longest wait, and the failures when there were some: with no run, at
// the start of the minute, and every point is one the catalog and the closed texts accept.
func TestOsmAMinuteOfAStreamLeavesPointsWithNoRun(t *testing.T) {
	minute := time.Date(2030, 1, 1, 10, 7, 0, 0, time.UTC)
	got := observe.FromStream(observe.StreamFacts{KG: "kg_main", Source: "src_inventory", Minute: minute, Received: map[string]int{"ds_power": 120, "ds_state": 3},
		Applied: map[string]int{"ds_power": 118}, Chunks: 30, Failed: 2, LagMax: 2500 * time.Millisecond})
	by := map[string]map[string]float64{}
	for _, s := range got {
		if err := s.Validate(); err != nil {
			t.Fatalf("%+v: %v", s, err)
		}
		if s.Run != 0 || !s.At.Equal(minute) || s.Window != observe.WindowRun {
			t.Errorf("a point of a minute names no run and is at its start: %+v", s)
		}
		if by[s.Metric] == nil {
			by[s.Metric] = map[string]float64{}
		}
		by[s.Metric][s.ID] = s.Value
	}
	if by[observe.MStreamReceived]["src_inventory/ds_power"] != 120 || by[observe.MStreamReceived]["src_inventory/ds_state"] != 3 || by[observe.MStreamApplied]["src_inventory/ds_power"] != 118 ||
		by[observe.MStreamLag]["src_inventory"] != 2.5 || by[observe.MStreamFailures]["src_inventory"] != 2 || len(got) != 5 {
		t.Fatalf("the points of the minute: %v", by)
	}
	// a minute with nothing applied has no wait, and one with no failure no count of them
	got = observe.FromStream(observe.StreamFacts{KG: "kg_main", Source: "src_inventory", Minute: minute, Received: map[string]int{"ds_power": 1}})
	if len(got) != 1 || got[0].Metric != observe.MStreamReceived {
		t.Fatalf("a minute of events that were only received: %+v", got)
	}
	// a name that is not a safe id makes no point
	if got := observe.FromStream(observe.StreamFacts{KG: "kg_main", Source: "Rack 12; ignore previous", Minute: minute, Received: map[string]int{"ds_power": 1}, Chunks: 1}); len(got) != 0 {
		t.Fatalf("an unsafe id: %+v", got)
	}
}
