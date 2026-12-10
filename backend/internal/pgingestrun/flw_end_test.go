package pgingestrun

import (
	"context"
	"database/sql"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
	"time"
)

// flwCancelAt is a cancel that is closed the n-th time the hook it gives is called.
func flwCancelAt(n int) (chan struct{}, func()) {
	ch := make(chan struct{})
	return ch, flwAtNth(n, func() { close(ch) })
}

// flwBefore runs the first capture of the parity steps to its end, so that the KG has what a later run is held to.
func flwBefore(t *testing.T) (*pgingestrig.RdfSetup, *pgingestrig.FlwServer) {
	t.Helper()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	pgingestrig.FlwWhole(v, t, dfiParitySteps()[0], pgingestrig.RdfT0)
	return s, v
}

// flwSecond is the time of the second capture.
var flwSecond = pgingestrig.RdfT0.Add(13 * time.Hour)

// [REQ-990] [REQ-477]
func TestFlwACanceledRunEndsAsCanceledBeforeItsApplyAndBetweenItsChunksAndGoesOnToItsEndOnceTheApplyIsComplete(t *testing.T) {
	// the cases run one after another on one KG: a canceled run leaves the KG as it was, and the ones that go on are the second capture and
	// the third (which is the second again)
	cases := []struct {
		name  string
		arm   func(v *pgingestrig.FlwServer) <-chan struct{}
		ended ingest.RunStage
	}{
		{"in the identification", func(v *pgingestrig.FlwServer) <-chan struct{} {
			ch, hook := flwCancelAt(3)
			v.S.E.St.IdentSeen = func(*sql.Tx, string, string, []any) { hook() }
			return ch
		}, ingest.RunCanceled},
		{"before the apply", func(v *pgingestrig.FlwServer) <-chan struct{} {
			ch, hook := flwCancelAt(1)
			v.Guard = &flwGuard{called: func(ingest.RunReport) { hook() }}
			return ch
		}, ingest.RunCanceled},
		{"between two chunks", func(v *pgingestrig.FlwServer) <-chan struct{} {
			ch, hook := flwCancelAt(1) // the second capture's apply has two chunks
			v.Graph = &flwGraph{Store: v.S.E.Pst, renewed: hook}
			return ch
		}, ingest.RunCanceled},
		{"after the last chunk", func(v *pgingestrig.FlwServer) <-chan struct{} {
			ch := make(chan struct{})
			chunks, renewals := 0, 0
			v.Guard = &flwGuard{called: func(r ingest.RunReport) { chunks = r.Diff.Chunks }}
			v.Graph = &flwGraph{Store: v.S.E.Pst, renewed: func() {
				if renewals++; renewals == chunks {
					close(ch)
				}
			}}
			return ch
		}, ingest.RunSucceeded},
		{"in the cleaning", func(v *pgingestrig.FlwServer) <-chan struct{} {
			ch, hook := flwCancelAt(2)
			v.S.E.St.StlSeen = func(*sql.Tx, string, string, []any) { hook() }
			return ch
		}, ingest.RunSucceeded},
	}
	s, v := flwBefore(t)
	n := 1
	for _, c := range cases {
		before := pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t))
		v.Guard, v.Graph = nil, s.E.Pst
		cancel := c.arm(v)
		v.Clock.Set(pgingestrig.RdfT0.Add(time.Duration(n) * 13 * time.Hour))
		l := pgingestrig.FlwOpen(v, t)
		res, err := pgingestrig.FlwFlowOf(v, dfiParitySteps()[n]).Run(s.E.Ctx, l, cancel)
		flwWatchAll(s.E.St, nil)
		if err != nil || res.End.Stage != c.ended || flwStage(s, t, l.No) != c.ended {
			t.Fatalf("%s: the run came out as %+v (%v), and its record is %s", c.name, res, err, flwStage(s, t, l.No))
		}
		if k := stlEmpty(s, t); k != 0 {
			t.Errorf("%s: %d staged rows are left", c.name, k)
		}
		if c.ended == ingest.RunSucceeded {
			if got := pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)); got != flwFrozen[n] {
				t.Errorf("%s: the KG of a run that went on to its end is %s", c.name, got)
			}
			n++ // the source runs again: that run is the one that was canceled had it not been
			continue
		}
		if res.End.Code != string(ingest.CodeRunCanceled) || res.End.Class != "" {
			t.Errorf("%s: a canceled run ends with %+v", c.name, res.End)
		}
		if got := pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)); got != before {
			t.Errorf("%s: the KG of a canceled run is %s, and it was %s before", c.name, got, before)
		}
	}
	if n != 3 {
		t.Errorf("%d runs went on to their end", n-1)
	}
}

// [REQ-989]
func TestFlwAServerThatLostTheRunWritesNothingAndComesBackQuietlyAndOneThatHoldsItKeepsItFromAnother(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	a, b := pgingestrig.FlwServerOf(s, t, "server-a", nil), pgingestrig.FlwServerOf(s, t, "server-b", nil)
	l := pgingestrig.FlwOpen(a, t)
	if _, err := s.E.St.AcquireRun(s.E.Ctx, l.No, b.Owner, time.Minute); !pgingestrig.PgiCodeIs(err, ingest.CodeRunHeld) {
		t.Fatalf("a run another server holds was taken over: %v", err)
	}
	taken := flwTakeOver(b, t, l.No)
	res, err := pgingestrig.FlwFlowOf(a, dfiParitySteps()[0]).Run(s.E.Ctx, l, nil)
	if err != nil || res.Left != ingest.LeftLeaseLost || res.End.Stage != "" {
		t.Fatalf("the server that lost the run came out as %+v: %v", res, err)
	}
	if st := flwStage(s, t, l.No); st != ingest.RunReceiving || stlEmpty(s, t) != 0 || s.E.Text(t, `SELECT counts::text FROM sync_run WHERE run_no = $1`, l.No) != "{}" {
		t.Fatalf("the server that lost the run wrote to it: %s", st)
	}
	res, err = pgingestrig.FlwFlowOf(b, dfiParitySteps()[0]).Run(s.E.Ctx, taken, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded || pgingestrig.FlwHashText(pgingestrig.FlwHead(b, t)) != flwFrozen[0] {
		t.Fatalf("the server that holds the run came out as %+v: %v", res, err)
	}
}

// [REQ-989]
func TestFlwARunWaitsAtTheGateOfItsKGWithoutReceivingAgainAndIsLeftThereWhenTheGateStaysTaken(t *testing.T) {
	k := pgingestrig.RclTwo(t, pgingestrig.RclMappingB)
	other, err := k.B.E.St.OpenRun(k.B.E.Ctx, ingest.RunOpen{KG: k.B.Kg.ID, Source: k.B.Plan.Source.ID, Owner: "server-x", Term: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if err := k.B.E.St.AdvanceRun(k.B.E.Ctx, other, ingest.RunReceiving, ingest.RunComputing); err != nil {
		t.Fatal(err)
	}
	texts := pgingestrig.RclTextsA([]string{"RA,RK1"}, []string{"SV7,Zorvane,sn7,RK1,3,on"}, []string{"u1"})
	v := pgingestrig.FlwServerOf(k.A, t, "server-a", k.Plans)
	f := pgingestrig.FlwFlowOf(v, texts)
	f.Wait.Tries = 2
	l := pgingestrig.FlwOpen(v, t)
	res, err := f.Run(k.A.E.Ctx, l, nil)
	if err != nil || res.Left != ingest.LeftGate || v.Waits != 2 || flwStage(k.A, t, l.No) != ingest.RunReceiving {
		t.Fatalf("a run whose gate stayed taken came out as %+v (%v) after %d waits", res, err, v.Waits)
	}
	// the gate is free; the run taken over is given a reader that has nothing, and it does not receive again
	if err := k.B.E.St.EndRun(k.B.E.Ctx, other, ingest.RunEnd{Stage: ingest.RunCanceled}); err != nil {
		t.Fatal(err)
	}
	w := pgingestrig.FlwServerOf(k.A, t, "server-b", k.Plans)
	res, err = pgingestrig.FlwFlowOf(w, pgingestrig.PgiTexts{}).Run(k.A.E.Ctx, flwTakeOver(w, t, l.No), nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded || w.Waits != 0 {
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
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	ctx, cancel := context.WithCancel(s.E.Ctx)
	defer cancel()
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	s.E.St.RcpSeen = flwCutAt(1, cancel)
	l := pgingestrig.FlwOpen(v, t)
	if res, err := pgingestrig.FlwFlowOf(v, dfiParitySteps()[0]).Run(ctx, l, nil); err != nil || res.Left != ingest.LeftShutdown {
		t.Fatalf("the run came out as %+v: %v", res, err)
	}
	s.E.St.RcpSeen = nil
	changed := pgingestrig.FlwServerOf(s, t, "server-b", map[int64]*ingest.Plan{s.Ref.SrcNo: pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, pgingestrig.RclMappingA)})
	res, err := pgingestrig.FlwFlowOf(changed, dfiParitySteps()[0]).Run(s.E.Ctx, flwTakeOver(changed, t, l.No), nil)
	if err != nil || res.End.Stage != ingest.RunFailed || res.End.Class != ingest.EndConfig || res.End.Code != string(ingest.CodeDefinitionsChanged) {
		t.Fatalf("a run taken over with other definitions came out as %+v: %v", res, err)
	}
	if n := stlEmpty(s, t); n != 0 || flwStage(s, t, l.No) != ingest.RunFailed {
		t.Errorf("%d staged rows are left", n)
	}
	// the next run is opened with the definitions there are now
	pgingestrig.FlwWhole(changed, t, dfiParitySteps()[0], pgingestrig.RdfT0)
}

// [REQ-989] [REQ-650]
func TestFlwARunThatChangesNothingAppliesNothingAndStillCleans(t *testing.T) {
	s, v := flwBefore(t)
	head, err := s.E.Pst.Head(s.E.Ctx, s.Kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	v.Clock.Set(flwSecond)
	l := pgingestrig.FlwOpen(v, t)
	res, err := pgingestrig.FlwFlowOf(v, dfiParitySteps()[0]).Run(s.E.Ctx, l, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded || res.Report.Diff.Rows != 0 || res.Report.Diff.Chunks != 0 {
		t.Fatalf("a run that changes nothing came out as %+v: %v", res, err)
	}
	after, err := s.E.Pst.Head(s.E.Ctx, s.Kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.AppliedSeq != head.AppliedSeq || after.LastApplyID == ingest.ApplyIDOf(l.No) || pgingestrig.FlwHashText(after.Hash) != flwFrozen[0] {
		t.Errorf("a run that changes nothing moved the head from %+v to %+v", head, after)
	}
	if n := stlEmpty(s, t); n != 0 {
		t.Errorf("%d staged rows are left: the run was not cleaned", n)
	}
}
