package ingest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The corners of the runner (ADR-0129): what it is not given, the record it cannot read or write at each place, the defaults of the wait.

// flwCloseNow is a hook that closes the cancel (once) and arms the failures given.
func flwCloseNow(ch chan struct{}, then func()) func() {
	return func() {
		select {
		case <-ch:
		default:
			close(ch)
			then()
		}
	}
}

// [REQ-990]
func TestFlwTheRunnerRefusesWhatItIsNotGivenAndLeavesARunWhoseRecordItCannotReadOrWrite(t *testing.T) {
	if _, err := (&Flow{}).Run(context.Background(), RunLease{}, nil); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a runner with nothing: %v", err)
	}
	if l := (flowLeft{why: LeftStuck, err: errors.New("broken")}); !strings.Contains(l.Error(), "stuck") || !strings.Contains(l.Error(), "broken") ||
		!strings.Contains((flowLeft{why: LeftOver}).Error(), "over") || l.Unwrap() == nil {
		t.Error("the words of a run that is left")
	}
	if done, err := (&flowRun{}).step(RunState{Stage: RunDiscarded}); done || !errors.As(err, new(flowLeft)) {
		t.Errorf("a run that is over is stepped: %v", err)
	}
	broken := errors.New("broken")
	other := kernel.HashBytes([]byte("other"))
	cases := []struct {
		name  string
		arm   func(k *flwKit, cancel chan struct{})
		stage RunStage // the stage the run is left in, or ended in
		left  string
		err   bool
	}{
		{"the counts of the end", func(k *flwKit, _ chan struct{}) { k.f.fail["RunTotals"] = []error{broken} }, RunSucceeded, "", true},
		{"a job that is not one", func(k *flwKit, _ chan struct{}) { k.f.stage, k.f.owns, k.f.job = RunComputing, true, 9 }, RunFailed, "", false},
		{"the problems", func(k *flwKit, _ chan struct{}) { k.f.fail["TallyProblems"] = []error{broken} }, RunFailed, "", false},
		{"a renewal while it waits at the gate", func(k *flwKit, _ chan struct{}) { k.f.gate, k.f.fail["RenewRun"] = 2, []error{broken} }, RunFailed, "", false},
		{"a renewal between chunks", func(k *flwKit, _ chan struct{}) { k.f.fail["RenewRun"] = []error{broken} }, RunFailed, "", false},
		{"a renewal in the volatile values", func(k *flwKit, _ chan struct{}) { k.f.fail["RenewRun"] = []error{nil, nil, nil, broken} }, RunVolatile, LeftStuck, true},
		{"the lease of the KG for the volatile values", func(k *flwKit, _ chan struct{}) { k.f.stage, k.scratch.held = RunVolatile, 10 }, RunVolatile, LeftKGLease, false},
		{"the lease of the KG for the confirmation", func(k *flwKit, _ chan struct{}) { k.f.stage, k.scratch.held = RunSettling, 10 }, RunSettling, LeftKGLease, false},
		{"an apply of a source that has no plan any more", func(k *flwKit, _ chan struct{}) { k.f.stage, k.f.applied, k.f.src = RunApplying, 1, 99 }, RunFailed, "", false},
		{"the lease of the KG to abandon", func(k *flwKit, _ chan struct{}) {
			k.f.stage, k.f.applied, k.f.defSet, k.scratch.held = RunApplying, 1, other, 10
		}, RunApplying, LeftKGLease, false},
		{"the KG to abandon", func(k *flwKit, _ chan struct{}) {
			k.f.stage, k.f.applied, k.f.defSet, k.f.fail["GetKG"] = RunApplying, 1, other, []error{broken}
		},
			RunFailed, "", false}, // an error that does not pass does not keep the run applying: it ends, since else it could neither be canceled nor give its KG back
		{"the progress to abandon", func(k *flwKit, _ chan struct{}) {
			k.f.stage, k.f.applied, k.f.defSet, k.f.fail["StagedProgress"] = RunApplying, 1, other, []error{broken}
		}, RunFailed, "", false},
		{"the record of a canceled run", func(k *flwKit, c chan struct{}) {
			k.f.hook["Begin:expand"] = flwCloseNow(c, func() { k.f.fail["RunState"] = []error{broken} })
		}, RunComputing, "", true},
		{"the abandon of a canceled run", func(k *flwKit, c chan struct{}) {
			k.f.hook["Chunk"] = flwCloseNow(c, func() { k.f.fail["Abandon"] = []error{broken} })
		}, RunCanceled, "", false},
		{"a canceled run ended by another server", func(k *flwKit, c chan struct{}) {
			k.f.hook["Begin:expand"] = flwCloseNow(c, func() { k.f.stage = RunFailed })
		}, RunFailed, LeftOver, false},
	}
	for _, c := range cases {
		k := flwKitOf(t)
		cancel := make(chan struct{})
		c.arm(k, cancel)
		res, err := flwGo(k, context.Background(), cancel)
		if k.f.stage != c.stage || res.Left != c.left || (err != nil) != c.err {
			t.Errorf("%s: the run came out as %+v (%v) and its record is %s", c.name, res, err, k.f.stage)
		}
	}
}

// [REQ-989]
func TestFlwTheWaitHasDefaultsAndStopsWhenTheServerGoesDown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepFor(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("a wait of a server that goes down: %v", err)
	}
	if err := sleepFor(context.Background(), time.Millisecond); err != nil {
		t.Error(err)
	}
	k := flwKitOf(t)
	k.flow.Wait = FlowWait{}
	k.flow.Sizes.VolatileLimit = 1
	k.flow.KGTerm = time.Minute
	if res, err := flwGo(k, context.Background(), nil); err != nil || res.End.Stage != RunSucceeded {
		t.Errorf("a run with the defaults came out as %+v: %v", res, err)
	}
}
