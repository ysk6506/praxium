package ingest

import (
	"context"
	"errors"
	"testing"
	"time"
)

// [REQ-1968]
// A run that waits for the gate of its KG, or for its lease, is woken when another run of the process lets them go, and does not lie idle for the rest of its interval; a wait
// that nothing wakes ends at its interval, and one of a server that goes down ends with its error.
func TestGatARunThatWaitsForTheGateIsWokenWhenAnotherRunLetsItGo(t *testing.T) {
	var bell gateBell
	woken := make(chan bool, 1)
	go func() {
		rung, err := bell.sleepOrRing(context.Background(), time.Hour)
		woken <- rung && err == nil
	}()
	time.Sleep(50 * time.Millisecond)
	bell.ring()
	select {
	case ok := <-woken:
		if !ok {
			t.Error("the wait ended, but not by the ring")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the run was not woken by the ring")
	}
	if rung, err := bell.sleepOrRing(context.Background(), time.Millisecond); rung || err != nil {
		t.Errorf("a wait that nothing wakes: %v %v", rung, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := bell.sleepOrRing(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("a wait of a server that goes down: %v", err)
	}
}
