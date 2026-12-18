package ingest

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// [REQ-1962]
// The outcome of a run says the other run it waits for, with its id, why and what to do; a run that waits for none says null. The refusal of the gate names the run
// whatever wraps it, and an error that is not one names none.
func TestGatTheOutcomeOfARunNamesTheRunItWaitsFor(t *testing.T) {
	none, err := json.Marshal(OutcomeOf(OutcomeInput{}))
	if err != nil || !strings.Contains(string(none), `"waiting_for":null`) {
		t.Fatalf("the outcome of a run that waits for no run: %s %v", none, err)
	}
	for _, c := range []struct{ reason, want string }{{WaitKGBusy, "is at work"}, {WaitOlderDefinitions, "older definitions"}} {
		out := OutcomeOf(OutcomeInput{Waiting: &RunWait{Run: 7, Reason: c.reason}})
		if out.Waiting == nil || out.Waiting.RunID != "R-000007" || out.Waiting.Reason != c.reason || !strings.Contains(out.Waiting.Message, "R-000007") || !strings.Contains(out.Waiting.Message, c.want) {
			t.Errorf("the outcome of a run that waits for the run 7 (%s): %+v", c.reason, out.Waiting)
		}
	}
	if out := OutcomeOf(OutcomeInput{Waiting: &RunWait{}}); out.Waiting != nil {
		t.Errorf("a run that waits for the run 0: %+v", out.Waiting)
	}
	gate := NewGateError(RunWait{Run: 3, Reason: WaitKGBusy}, "another run of the KG is at work")
	wrapped := errors.Join(errors.New("context"), gate)
	if w, ok := WaitOf(wrapped); !ok || w.Run != 3 || w.Reason != WaitKGBusy {
		t.Errorf("the run the wrapped refusal names: %+v %v", w, ok)
	}
	if _, ok := WaitOf(errors.New("another")); ok {
		t.Error("an error that is not the gate's names a run")
	}
}
