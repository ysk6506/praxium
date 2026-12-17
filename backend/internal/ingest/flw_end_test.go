package ingest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// How a run of the runner ends and how it is left, on fakes (ADR-0129).

// flwVerdict is a guard whose verdict and error are given.
type flwVerdict struct {
	v   GuardVerdict
	err error
}

func (g flwVerdict) Judge(context.Context, RunReport) (GuardVerdict, error) { return g.v, g.err }

// flwCloseOn closes a cancel when the call of the name is noted, and makes the call fail as one whose context was canceled when fails.
func flwCloseOn(k *flwKit, name string, fails bool) chan struct{} {
	ch := make(chan struct{})
	k.f.hook[name] = func() {
		select {
		case <-ch:
		default:
			close(ch)
		}
	}
	if fails {
		k.f.fail[name] = []error{context.Canceled}
	}
	return ch
}

// [REQ-990] [REQ-477]
func TestFlwACanceledRunEndsBeforeItsApplyAndBetweenItsChunksAndGoesOnToItsEndOnceItsApplyIsComplete(t *testing.T) {
	cases := []struct {
		name    string
		arm     func(k *flwKit) chan struct{}
		ended   RunStage
		abandon bool
	}{
		{"in the receiving", func(k *flwKit) chan struct{} { return flwCloseOn(k, "Receive", true) }, RunCanceled, false},
		{"in the computing", func(k *flwKit) chan struct{} { return flwCloseOn(k, "Begin:expand", false) }, RunCanceled, false},
		{"before the first chunk", func(k *flwKit) chan struct{} { return flwCloseOn(k, "StagedProgress", false) }, RunCanceled, false},
		{"between two chunks", func(k *flwKit) chan struct{} { return flwCloseOn(k, "Chunk", false) }, RunCanceled, true},
		{"once the apply is complete", func(k *flwKit) chan struct{} {
			ch := make(chan struct{})
			k.f.fail["RenewLease"] = []error{nil, nil, context.Canceled}
			k.f.hook["RenewLease"] = func() {
				if k.f.applied == 3 && k.f.stage == RunApplying {
					close(ch)
				}
			}
			return ch
		}, RunSucceeded, false},
		{"in the volatile values", func(k *flwKit) chan struct{} { return flwCloseOn(k, "Volatile", true) }, RunSucceeded, false},
		{"in the cleaning", func(k *flwKit) chan struct{} { return flwCloseOn(k, "Settle:2", true) }, RunSucceeded, false},
	}
	for _, c := range cases {
		k := flwKitOf(t)
		cancel := c.arm(k)
		res, err := flwGo(k, context.Background(), cancel)
		if err != nil || res.End.Stage != c.ended || k.f.stage != c.ended {
			t.Errorf("%s: the run came out as %+v (%v): %s", c.name, res, err, strings.Join(k.f.log, " "))
			continue
		}
		if c.ended == RunCanceled && (res.End.Code != string(CodeRunCanceled) || k.f.end != res.End) {
			t.Errorf("%s: the run ended with %+v", c.name, res.End)
		}
		if got := strings.Contains(k.f.flwCalls("Abandon"), "Abandon"); got != c.abandon {
			t.Errorf("%s: the apply was abandoned %v", c.name, got)
		}
	}
}

// [REQ-990]
func TestFlwAServerThatGoesDownOrLostTheRunLeavesItAndARunThatIsOverOrWaitsIsLeftToo(t *testing.T) {
	k := flwKitOf(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancelled := make(chan struct{})
	k.f.hook["Begin:expand"] = func() {
		cancel()
		close(cancelled) // the server going down wins over the person's cancel
	}
	k.f.fail["Begin:expand"] = []error{context.Canceled}
	if res, err := flwGo(k, ctx, cancelled); err != nil || res.Left != LeftShutdown || k.f.stage != RunComputing || k.f.flwCalls("EndRunEmptied") != "" {
		t.Errorf("a run whose server went down came out as %+v: %v", res, err)
	}
	for _, c := range []struct {
		name string
		arm  func(f *flwFake)
		left string
	}{
		{"lost", func(f *flwFake) { f.lost = true }, LeftLeaseLost},
		{"over", func(f *flwFake) { f.stage = RunSucceeded }, LeftOver},
		{"waits for a confirmation", func(f *flwFake) { f.stage = RunAwaitingConfirmation }, LeftAwaiting},
		{"ended by another server while it worked", func(f *flwFake) {
			f.hook["Begin:objects"] = func() { f.stage = RunFailed }
			f.fail["Begin:objects"] = []error{kernel.Errorf(CodeRunStage, "the run is over")}
		}, LeftOver},
		{"taken over while it ended", func(f *flwFake) {
			f.fail["Begin:objects"] = []error{kernel.Errorf(kernel.CodeInvalidValue, "no")}
			f.fail["EndRunEmptied"] = []error{kernel.Errorf(CodeRunLeaseLost, "another server")}
		}, LeftLeaseLost},
	} {
		k := flwKitOf(t)
		c.arm(k.f)
		if res, err := flwGo(k, context.Background(), nil); err != nil || res.Left != c.left || res.End.Stage != "" {
			t.Errorf("a run that is %s came out as %+v: %v", c.name, res, err)
		}
	}
}

// [REQ-990] [REQ-653]
func TestFlwAFailedRunEndsByTheClassOfItsErrorWithItsApplyAbandonedAndIsNotEndedOnceItsApplyIsComplete(t *testing.T) {
	other := kernel.HashBytes([]byte("other definitions"))
	cases := []struct {
		name    string
		arm     func(f *flwFake)
		end     RunEnd
		left    string
		abandon bool
	}{
		{"a value", func(f *flwFake) {
			f.fail["Begin:objects"] = []error{kernel.Errorf(kernel.CodeInvalidValue, "the cell SV1 is not a number")}
		},
			RunEnd{Stage: RunFailed, Class: EndConfig, Code: "invalid_value"}, "", false},
		{"the definitions", func(f *flwFake) { f.defSet = other }, RunEnd{Stage: RunFailed, Class: EndConfig, Code: string(CodeDefinitionsChanged)}, "", false},
		{"no plan of the source", func(f *flwFake) { f.src = 99 }, RunEnd{Stage: RunFailed, Class: EndConfig, Code: string(CodeDefinitionsChanged)}, "", false},
		{"a chunk", func(f *flwFake) { f.fail["Chunk"] = []error{nil, errors.New("broken")} },
			RunEnd{Stage: RunFailed, Class: EndProduct, Code: string(kernel.CodeInternal)}, "", true},
		{"a half done apply that is another's", func(f *flwFake) {
			half := kernel.Errorf(graph.CodeApplyInProgress, "an apply of the KG is open")
			f.fail["StagedProgress"] = []error{half, half}
		}, RunEnd{Stage: RunFailed, Class: EndTransient, Code: string(graph.CodeApplyInProgress)}, "", false},
		{"a chunk and an abandon that both break", func(f *flwFake) {
			f.fail["Chunk"] = []error{nil, errors.New("broken")}
			f.fail["Abandon"] = []error{errors.New("the apply cannot be taken back")}
		}, RunEnd{Stage: RunFailed, Class: EndProduct, Code: string(kernel.CodeInternal)}, "", true},
		{"the head that keeps moving", func(f *flwFake) {
			moved := kernel.Errorf(graph.CodeHeadMoved, "moved")
			f.fail["Chunk"] = []error{moved, moved, moved, moved}
		}, RunEnd{Stage: RunFailed, Class: EndTransient, Code: string(graph.CodeHeadMoved)}, "", false},
		{"after the last chunk", func(f *flwFake) { f.fail["RenewLease"] = []error{nil, nil, errors.New("broken")} }, RunEnd{}, LeftStuck, false},
		{"the volatile values", func(f *flwFake) { f.fail["Volatile"] = []error{errors.New("broken")} }, RunEnd{}, LeftStuck, false},
		{"the cleaning", func(f *flwFake) { f.fail["Settle:3"] = []error{errors.New("broken")} }, RunEnd{}, LeftStuck, false},
	}
	for _, c := range cases {
		k := flwKitOf(t)
		c.arm(k.f)
		res, err := flwGo(k, context.Background(), nil)
		c.end.Reason = res.End.Reason
		if res.End != c.end || res.Left != c.left || (c.left == LeftStuck) != (err != nil) {
			t.Errorf("%s: the run came out as %+v: %v", c.name, res, err)
		}
		if strings.Contains(res.End.Reason, "SV1") || (c.end.Stage != "" && res.End.Reason == "") {
			t.Errorf("%s: the run keeps the words %q", c.name, res.End.Reason)
		}
		if got := strings.Contains(k.f.flwCalls("Abandon"), "Abandon"); got != c.abandon {
			t.Errorf("%s: the apply was abandoned %v", c.name, got)
		}
	}
	// a run that is that far ends as it began, whatever the definitions are now
	k := flwKitOf(t)
	k.f.stage, k.f.defSet = RunSettling, other
	if res, err := flwGo(k, context.Background(), nil); err != nil || res.End.Stage != RunSucceeded {
		t.Errorf("a run that is cleaning with other definitions came out as %+v: %v", res, err)
	}
	// the record cannot be read or written
	k = flwKitOf(t)
	k.f.fail["Begin:objects"] = []error{errors.New("broken")}
	k.f.fail["EndRunEmptied"] = []error{errors.New("the database is gone")}
	if _, err := flwGo(k, context.Background(), nil); err == nil || k.f.stage != RunComputing {
		t.Errorf("a run that could not be ended: %v", err)
	}
	k = flwKitOf(t)
	k.f.fail["Begin:objects"] = []error{errors.New("broken")}
	k.f.hook["Begin:objects"] = func() { k.f.fail["RunState"] = []error{errors.New("the database is gone")} }
	if _, err := flwGo(k, context.Background(), nil); err == nil || k.f.stage != RunComputing {
		t.Errorf("a run whose record could not be read: %v", err)
	}
}

// [REQ-990]
func TestFlwTheClassOfAnErrorIsTheTableOfTheDesignAndTheWordsARunKeepsHoldNoValueOfTheSource(t *testing.T) {
	cases := []struct {
		err   error
		class EndClass
		code  string
	}{
		{NewSourceError(SrcAuthFailed, "the source refused the credentials", nil), EndConfig, "source_auth_failed"},
		{NewSourceError(SrcTimeout, "the source did not answer", nil), EndTransient, "source_timeout"},
		{NewSourceError("what", "?", nil), EndProduct, "source_internal"},
		{kernel.Errorf(CodeDefinitionsChanged, "x"), EndConfig, string(CodeDefinitionsChanged)},
		{kernel.Errorf(kernel.CodeConflict, "x"), EndConfig, "conflict"},
		{kernel.Errorf(graph.CodeSemanticTooLow, "x"), EndConfig, string(graph.CodeSemanticTooLow)},
		{kernel.Errorf(graph.CodeApplyInProgress, "x"), EndTransient, string(graph.CodeApplyInProgress)},
		{kernel.Errorf(graph.CodeGenerationChanged, "x"), EndTransient, string(graph.CodeGenerationChanged)},
		{kernel.Errorf("pgconn_connection_lost", "x"), EndTransient, "pgconn_connection_lost"},
		{kernel.Errorf("pgconn_outcome_unknown", "x"), EndTransient, "pgconn_outcome_unknown"},
		{kernel.Errorf(CodeRunStage, "x"), EndProduct, string(CodeRunStage)},
		{context.DeadlineExceeded, EndTransient, "internal"},
		{errors.New("x"), EndProduct, "internal"},
		{kernel.Errorf(graph.CodeBatchInvalid, "x"), EndProduct, string(graph.CodeBatchInvalid)},
	}
	for _, c := range cases {
		if class, code := ClassifyRunError(c.err); class != c.class || code != c.code {
			t.Errorf("%v is %s/%s, not %s/%s", c.err, class, code, c.class, c.code)
		}
	}
	words := map[string]bool{}
	for _, err := range []error{NewSourceError(SrcAuthFailed, "the source refused the credentials", nil), kernel.Errorf(kernel.CodeInvalidValue, "SV1"),
		context.DeadlineExceeded, kernel.Errorf(kernel.CodeInternal, "SV1")} {
		w := RunErrorReason(err)
		if w == "" || strings.Contains(w, "SV1") || words[w] {
			t.Errorf("%v keeps the words %q", err, w)
		}
		words[w] = true
	}
}

// [REQ-989]
func TestFlwTheRunnerWaitsForTheLeaseOfTheKGAndHeadsThatMovedAndTheGuardStopsARunBeforeItsApply(t *testing.T) {
	k := flwKitOf(t)
	k.scratch.held = 1
	moved := kernel.Errorf(graph.CodeHeadMoved, "moved")
	k.f.fail["Chunk"] = []error{moved, nil, moved, moved}
	if res, err := flwGo(k, context.Background(), nil); err != nil || res.End.Stage != RunSucceeded || k.sleeps != 1 || k.f.applied != 3 {
		t.Fatalf("a run that waited for the lease of the KG came out as %+v (%v) after %d waits", res, err, k.sleeps)
	}
	k = flwKitOf(t)
	k.scratch.held = 10
	if res, err := flwGo(k, context.Background(), nil); err != nil || res.Left != LeftKGLease || k.f.stage != RunApplying || k.sleeps != 3 {
		t.Fatalf("a run whose KG stays leased came out as %+v (%v) after %d waits", res, err, k.sleeps)
	}
	k = flwKitOf(t)
	k.flow.Guard = flwVerdict{v: GuardVerdict{Stop: true, Code: "first_apply"}}
	if res, err := flwGo(k, context.Background(), nil); err != nil || res.End != (RunEnd{Stage: RunCanceled, Code: "first_apply"}) || k.f.flwCalls("Advance:applying") != "" {
		t.Errorf("a run the guard stopped came out as %+v: %v", res, err)
	}
	k = flwKitOf(t)
	k.flow.Guard = flwVerdict{}
	if res, err := flwGo(k, context.Background(), nil); err != nil || res.End.Stage != RunSucceeded {
		t.Errorf("a run the guard let go came out as %+v: %v", res, err)
	}
	k = flwKitOf(t)
	k.flow.Guard = flwVerdict{err: errors.New("broken")}
	if res, err := flwGo(k, context.Background(), nil); err != nil || res.End.Stage != RunFailed {
		t.Errorf("a run whose guard failed came out as %+v: %v", res, err)
	}
	k = flwKitOf(t)
	k.flow.Guard = flwVerdict{}
	k.f.fail["RunTotals"] = []error{errors.New("broken")}
	if res, err := flwGo(k, context.Background(), nil); err != nil || res.End.Stage != RunFailed {
		t.Errorf("a run whose counts could not be read for the guard came out as %+v: %v", res, err)
	}
}

// [REQ-989]
func TestFlwACleaningTakenOverConfirmsTheGraphOnlyWhenItsFirstJobIsLeftAndVolatileValuesBeginAgain(t *testing.T) {
	for _, c := range []struct {
		job  SettleJob
		seal string
	}{{0, "Seal"}, {SettleJobConfirm, "Seal"}, {SettleJobRaw, ""}} {
		k := flwKitOf(t)
		k.f.stage, k.f.settle = RunSettling, c.job
		if res, err := flwGo(k, context.Background(), nil); err != nil || res.End.Stage != RunSucceeded || k.f.flwCalls("Seal") != c.seal {
			t.Errorf("a cleaning taken over at the job %d came out as %+v (%v): %s", c.job, res, err, k.f.flwCalls("Seal"))
		}
	}
	k := flwKitOf(t)
	k.f.stage = RunVolatile
	if res, err := flwGo(k, context.Background(), nil); err != nil || res.End.Stage != RunSucceeded || k.f.flwCalls("Volatile") != "Volatile Volatile" {
		t.Errorf("the volatile values taken over came out as %+v (%v): %s", res, err, k.f.flwCalls("Volatile"))
	}
	k = flwKitOf(t)
	k.f.stage = RunSettling
	k.f.fail["Seal"] = []error{errors.New("broken")}
	if res, err := flwGo(k, context.Background(), nil); err == nil || res.Left != LeftStuck {
		t.Errorf("a confirmation that failed came out as %+v: %v", res, err)
	}
	k = flwKitOf(t)
	k.f.stage = RunApplying
	k.f.fail["GetKG"] = []error{errors.New("broken")}
	if res, _ := flwGo(k, context.Background(), nil); res.End.Stage != RunFailed {
		t.Errorf("a KG that could not be read came out as %+v", res)
	}
}
