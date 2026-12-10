package pgingestrun

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
)

// cfvAtRead is a hook of the computation of the objects that cancels the context when it is told the n-th read of the objects of a page:
// the pages before it are put, and the server goes down before the next one.
func cfvAtRead(n int, cancel context.CancelFunc) pgingest.IdentObserver {
	seen := 0
	return func(_ *sql.Tx, what, _ string, _ []any) {
		if what == "read the objects" {
			if seen++; seen == n {
				cancel()
			}
		}
	}
}

// cfvTwoSources is a KG with the two sources of the order of the sources (one rank, so the ids decide), the first source's texts run, and
// the second source's server with pages of three lines in the computation of the objects.
func cfvTwoSources(t *testing.T) pgingestrig.PrkKG {
	t.Helper()
	planA, planB := pgingestrig.PrkPlans(t, -1, -1)
	k := pgingestrig.PrkNew(t, planA, planB, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, k.Va, pgingestrig.PrkTextsA, 0))
	k.Vb.Sizes.RecomputeLines, k.Vb.Sizes.ObjectMax = 3, 3
	return k
}

// The run of the second source of a KG of two sources is cut off inside its computation of the objects (after its first page) and inside
// its apply (after the safeguards let it go on), and other servers take it over (ADR-0154): the counts of the attributes two sources gave
// are counted once, and the reasons of the safeguards the run keeps are the ones a run that was not cut off keeps.
//
// [REQ-774] [REQ-994] [REQ-990]
func TestCfvARunOfTwoSourcesTakenOverCountsTheAttributesOnceAndKeepsTheReasonsOfARunThatWasNot(t *testing.T) {
	ref := cfvTwoSources(t)
	refLease, want := pgingestrig.PrkGo(ref.Vb, t, pgingestrig.PrkTextsB, 1, pgingestrig.GrdSafeguard(ref.B, t, ingest.CommandLinePolicy))
	pgingestrig.PrkOK(t, "the run that was not cut off", want)
	if rc := want.Report.Recompute; rc.MultiSource == 0 || rc.BySourceID != rc.MultiSource {
		t.Fatalf("the case does not count anything: %+v", rc)
	}
	wantGuard := pgingestrig.GrdCounts(ref.B, t, refLease.No, "guard")
	if wantGuard != `[{"code": "first_apply", "stop": false}]` {
		t.Fatalf("the run that was not cut off keeps %s", wantGuard)
	}
	k := cfvTwoSources(t)
	cuts := []struct {
		name  string
		stage ingest.RunStage
		arm   func(v *pgingestrig.FlwServer, cancel context.CancelFunc)
	}{
		{"after the first page of the objects", ingest.RunComputing, func(v *pgingestrig.FlwServer, cancel context.CancelFunc) { v.S.E.St.RcpSeen = cfvAtRead(2, cancel) }},
		{"after the first chunk of the apply", ingest.RunApplying, flwRenewal(1)},
		{"the end", "", nil},
	}
	var l ingest.RunLease
	for i, c := range cuts {
		v := pgingestrig.FlwServerOf(k.B, t, fmt.Sprintf("server-%d", i), map[int64]*ingest.Plan{k.A.Ref.SrcNo: k.A.Plan, k.B.Ref.SrcNo: k.B.Plan})
		v.Sizes.RecomputeLines, v.Sizes.ObjectMax = 3, 3
		v.Guard = pgingestrig.GrdSafeguard(k.B, t, ingest.CommandLinePolicy)
		v.Clock.Set(pgingestrig.GrdAt(1))
		if i == 0 {
			l = pgingestrig.FlwOpen(v, t)
		} else {
			l = flwTakeOver(v, t, l.No)
		}
		ctx, cancel := context.WithCancel(k.B.E.Ctx)
		if c.arm != nil {
			c.arm(v, cancel)
		}
		res, err := pgingestrig.FlwFlowOf(v, pgingestrig.PrkTextsB).Run(ctx, l, nil)
		cancel()
		flwWatchAll(k.B.E.St, nil)
		if c.arm != nil {
			if err != nil || res.Left != ingest.LeftShutdown || flwStage(k.B, t, l.No) != c.stage {
				t.Fatalf("%s: the run came out as %+v (%v) and its record is %s", c.name, res, err, flwStage(k.B, t, l.No))
			}
			continue
		}
		pgingestrig.PrkOK(t, "the run taken over", res)
		if got, exp := res.Report.Recompute, want.Report.Recompute; got != exp {
			t.Errorf("the counts of the objects of the run taken over are %+v, and of a run that was not cut off %+v", got, exp)
		}
		if got, exp := grdReport(t, res.Report), grdReport(t, want.Report); got != exp {
			t.Errorf("the report of the run taken over is\n%s\nand of a run that was not cut off\n%s", got, exp)
		}
		if got := pgingestrig.GrdCounts(k.B, t, l.No, "guard"); got != wantGuard || cfvGuardText(t, res.Guard) != cfvGuardText(t, want.Guard) {
			t.Errorf("the run taken over keeps %s and gives %+v", got, res.Guard)
		}
	}
	if a, b := pgingestrig.GrdContent(k.A, t), pgingestrig.GrdContent(ref.A, t); a != b {
		t.Errorf("the KG of the run taken over is not the one of a run that was not cut off:\n%s\n---\n%s", a, b)
	}
}
