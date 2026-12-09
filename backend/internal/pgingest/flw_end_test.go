package pgingest

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// How a run ends and how it is left (ADR-0129): a person who cancels a run ends it as canceled before its apply and between its chunks (the
// apply is abandoned), and not once the apply is complete; a server that lost the run writes nothing; a run waits at the gate of the KG
// without receiving again; a run taken over after the definitions changed fails; a run that changes nothing applies nothing.

// flwCancelAt is a cancel that is closed the n-th time the hook it gives is called.
func flwCancelAt(n int) (chan struct{}, func()) {
	ch := make(chan struct{})
	return ch, flwAtNth(n, func() { close(ch) })
}

// flwBefore runs the first capture of the parity steps to its end, so that the KG has what a later run is held to.
func flwBefore(t *testing.T) (*rdfSetup, *flwServer) {
	t.Helper()
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	flwWhole(v, t, dfiParitySteps()[0], rdfT0)
	return s, v
}

// flwSecond is the time of the second capture.
var flwSecond = rdfT0.Add(13 * time.Hour)

// [REQ-990] [REQ-477]
func TestFlwACanceledRunEndsAsCanceledBeforeItsApplyAndBetweenItsChunksAndGoesOnToItsEndOnceTheApplyIsComplete(t *testing.T) {
	// the cases run one after another on one KG: a canceled run leaves the KG as it was, and the ones that go on are the second capture and
	// the third (which is the second again)
	cases := []struct {
		name  string
		arm   func(v *flwServer) <-chan struct{}
		ended ingest.RunStage
	}{
		{"in the identification", func(v *flwServer) <-chan struct{} {
			ch, hook := flwCancelAt(3)
			v.s.e.st.identSeen = func(*sql.Tx, string, string, []any) { hook() }
			return ch
		}, ingest.RunCanceled},
		{"before the apply", func(v *flwServer) <-chan struct{} {
			ch, hook := flwCancelAt(1)
			v.guard = &flwGuard{called: func(ingest.RunReport) { hook() }}
			return ch
		}, ingest.RunCanceled},
		{"between two chunks", func(v *flwServer) <-chan struct{} {
			ch, hook := flwCancelAt(1) // the second capture's apply has two chunks
			v.graph = &flwGraph{Store: v.s.e.pst, renewed: hook}
			return ch
		}, ingest.RunCanceled},
		{"after the last chunk", func(v *flwServer) <-chan struct{} {
			ch := make(chan struct{})
			chunks, renewals := 0, 0
			v.guard = &flwGuard{called: func(r ingest.RunReport) { chunks = r.Diff.Chunks }}
			v.graph = &flwGraph{Store: v.s.e.pst, renewed: func() {
				if renewals++; renewals == chunks {
					close(ch)
				}
			}}
			return ch
		}, ingest.RunSucceeded},
		{"in the cleaning", func(v *flwServer) <-chan struct{} {
			ch, hook := flwCancelAt(2)
			v.s.e.st.stlSeen = func(*sql.Tx, string, string, []any) { hook() }
			return ch
		}, ingest.RunSucceeded},
	}
	s, v := flwBefore(t)
	n := 1
	for _, c := range cases {
		before := flwHashText(flwHead(v, t))
		v.guard, v.graph = nil, s.e.pst
		cancel := c.arm(v)
		v.clock.Set(rdfT0.Add(time.Duration(n) * 13 * time.Hour))
		l := flwOpen(v, t)
		res, err := flwFlowOf(v, dfiParitySteps()[n]).Run(s.e.ctx, l, cancel)
		flwWatchAll(s.e.st, nil)
		if err != nil || res.End.Stage != c.ended || flwStage(s, t, l.No) != c.ended {
			t.Fatalf("%s: the run came out as %+v (%v), and its record is %s", c.name, res, err, flwStage(s, t, l.No))
		}
		if k := stlEmpty(s, t); k != 0 {
			t.Errorf("%s: %d staged rows are left", c.name, k)
		}
		if c.ended == ingest.RunSucceeded {
			if got := flwHashText(flwHead(v, t)); got != flwFrozen[n] {
				t.Errorf("%s: the KG of a run that went on to its end is %s", c.name, got)
			}
			n++ // the source runs again: that run is the one that was canceled had it not been
			continue
		}
		if res.End.Code != string(ingest.CodeRunCanceled) || res.End.Class != "" {
			t.Errorf("%s: a canceled run ends with %+v", c.name, res.End)
		}
		if got := flwHashText(flwHead(v, t)); got != before {
			t.Errorf("%s: the KG of a canceled run is %s, and it was %s before", c.name, got, before)
		}
	}
	if n != 3 {
		t.Errorf("%d runs went on to their end", n-1)
	}
}

// [REQ-989]
func TestFlwAServerThatLostTheRunWritesNothingAndComesBackQuietlyAndOneThatHoldsItKeepsItFromAnother(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	a, b := flwServerOf(s, t, "server-a", nil), flwServerOf(s, t, "server-b", nil)
	l := flwOpen(a, t)
	if _, err := s.e.st.AcquireRun(s.e.ctx, l.No, b.owner, time.Minute); !pgiCodeIs(err, ingest.CodeRunHeld) {
		t.Fatalf("a run another server holds was taken over: %v", err)
	}
	taken := flwTakeOver(b, t, l.No)
	res, err := flwFlowOf(a, dfiParitySteps()[0]).Run(s.e.ctx, l, nil)
	if err != nil || res.Left != ingest.LeftLeaseLost || res.End.Stage != "" {
		t.Fatalf("the server that lost the run came out as %+v: %v", res, err)
	}
	if st := flwStage(s, t, l.No); st != ingest.RunReceiving || stlEmpty(s, t) != 0 || s.e.text(t, `SELECT counts::text FROM sync_run WHERE run_no = $1`, l.No) != "{}" {
		t.Fatalf("the server that lost the run wrote to it: %s", st)
	}
	res, err = flwFlowOf(b, dfiParitySteps()[0]).Run(s.e.ctx, taken, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded || flwHashText(flwHead(b, t)) != flwFrozen[0] {
		t.Fatalf("the server that holds the run came out as %+v: %v", res, err)
	}
}

// [REQ-989]
func TestFlwARunWaitsAtTheGateOfItsKGWithoutReceivingAgainAndIsLeftThereWhenTheGateStaysTaken(t *testing.T) {
	k := rclTwo(t, rclMappingB)
	other, err := k.b.e.st.OpenRun(k.b.e.ctx, ingest.RunOpen{KG: k.b.kg.ID, Source: k.b.plan.Source.ID, Owner: "server-x", Term: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if err := k.b.e.st.AdvanceRun(k.b.e.ctx, other, ingest.RunReceiving, ingest.RunComputing); err != nil {
		t.Fatal(err)
	}
	texts := rclTextsA([]string{"RA,RK1"}, []string{"SV7,Zorvane,sn7,RK1,3,on"}, []string{"u1"})
	v := flwServerOf(k.a, t, "server-a", k.plans)
	f := flwFlowOf(v, texts)
	f.Wait.Tries = 2
	l := flwOpen(v, t)
	res, err := f.Run(k.a.e.ctx, l, nil)
	if err != nil || res.Left != ingest.LeftGate || v.waits != 2 || flwStage(k.a, t, l.No) != ingest.RunReceiving {
		t.Fatalf("a run whose gate stayed taken came out as %+v (%v) after %d waits", res, err, v.waits)
	}
	// the gate is free; the run taken over is given a reader that has nothing, and it does not receive again
	if err := k.b.e.st.EndRun(k.b.e.ctx, other, ingest.RunEnd{Stage: ingest.RunCanceled}); err != nil {
		t.Fatal(err)
	}
	w := flwServerOf(k.a, t, "server-b", k.plans)
	res, err = flwFlowOf(w, pgiTexts{}).Run(k.a.e.ctx, flwTakeOver(w, t, l.No), nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded || w.waits != 0 {
		t.Fatalf("the run taken over came out as %+v: %v", res, err)
	}
	records := 0
	for _, d := range res.Report.Datasets {
		records += d.Records
	}
	if records != 3 || res.Report.Identify.NewObjects != 3 {
		t.Errorf("the run that waited at the gate received again or lost what it received: %+v", res.Report)
	}
}

// [REQ-990]
func TestFlwARunTakenOverAfterTheDefinitionsOfItsKGChangedFailsAsConfigWithItsStagedTablesEmptied(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	ctx, cancel := context.WithCancel(s.e.ctx)
	defer cancel()
	v := flwServerOf(s, t, "server-a", nil)
	s.e.st.rcpSeen = flwCutAt(1, cancel)
	l := flwOpen(v, t)
	if res, err := flwFlowOf(v, dfiParitySteps()[0]).Run(ctx, l, nil); err != nil || res.Left != ingest.LeftShutdown {
		t.Fatalf("the run came out as %+v: %v", res, err)
	}
	s.e.st.rcpSeen = nil
	changed := flwServerOf(s, t, "server-b", map[int64]*ingest.Plan{s.ref.SrcNo: pgiPlan(t, rclSourceA, rclMappingA)})
	res, err := flwFlowOf(changed, dfiParitySteps()[0]).Run(s.e.ctx, flwTakeOver(changed, t, l.No), nil)
	if err != nil || res.End.Stage != ingest.RunFailed || res.End.Class != ingest.EndConfig || res.End.Code != string(ingest.CodeDefinitionsChanged) {
		t.Fatalf("a run taken over with other definitions came out as %+v: %v", res, err)
	}
	if n := stlEmpty(s, t); n != 0 || flwStage(s, t, l.No) != ingest.RunFailed {
		t.Errorf("%d staged rows are left", n)
	}
	// the next run is opened with the definitions there are now
	flwWhole(changed, t, dfiParitySteps()[0], rdfT0)
}

// [REQ-989] [REQ-650]
func TestFlwARunThatChangesNothingAppliesNothingAndStillCleans(t *testing.T) {
	s, v := flwBefore(t)
	head, err := s.e.pst.Head(s.e.ctx, s.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	v.clock.Set(flwSecond)
	l := flwOpen(v, t)
	res, err := flwFlowOf(v, dfiParitySteps()[0]).Run(s.e.ctx, l, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded || res.Report.Diff.Rows != 0 || res.Report.Diff.Chunks != 0 {
		t.Fatalf("a run that changes nothing came out as %+v: %v", res, err)
	}
	after, err := s.e.pst.Head(s.e.ctx, s.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.AppliedSeq != head.AppliedSeq || after.LastApplyID == ingest.ApplyIDOf(l.No) || flwHashText(after.Hash) != flwFrozen[0] {
		t.Errorf("a run that changes nothing moved the head from %+v to %+v", head, after)
	}
	if n := stlEmpty(s, t); n != 0 {
		t.Errorf("%d staged rows are left: the run was not cleaned", n)
	}
}
