package ingestsvc_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// rvwEnded collects what the Ended hook of a service (the copy into FalkorDB after a run) was told.
type rvwEnded struct {
	mu    sync.Mutex
	stage []ingest.RunStage
}

func (r *rvwEnded) hook(_ context.Context, _ int64, _ graph.KGID, res ingest.FlowResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stage = append(r.stage, res.End.Stage)
}

func (r *rvwEnded) succeeded() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, st := range r.stage {
		if st == ingest.RunSucceeded {
			n++
		}
	}
	return n
}

// [REQ-416] [REQ-492] [REQ-482]
// A run started to be applied after confirmation computes and waits with its difference in its report, writing nothing to the KG and
// calling no hook that follows an apply. The source is held (a start is 409) and another source is not. Confirm computes it again and
// applies it, and then the hook that follows an apply is called, as it is for any run that succeeded.
func TestRvwAReviewedRunWaitsAndIsAppliedWhenConfirmed(t *testing.T) {
	e := svcOpen(t)
	e.svcDefine()
	e.svcDefineSmall("other")
	ended := &rvwEnded{}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Ended = ended.hook })
	no, err := s.StartApply(e.ctx, "svc", "src_inv", nil, ingest.ApplyAfterConfirmation)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.Left != ingest.LeftAwaiting {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	run, err := s.Get(e.ctx, no)
	if err != nil {
		t.Fatal(err)
	}
	if run.Stage != string(ingest.RunAwaitingConfirmation) || run.ApplyMode != ingest.ApplyAfterConfirmation || run.Review.Round != 1 || run.Review.Changed ||
		run.Report.Diff.Rows == 0 || run.Report.Identify.NewObjects == 0 || !run.EndedAt.IsZero() {
		t.Fatalf("the run that waits: %+v", run)
	}
	if rows := e.svcHead(e.kg.ID).Rows; rows != 0 {
		t.Fatalf("the run wrote %d rows to the KG before it was confirmed", rows)
	}
	if _, err := s.Start(e.ctx, "svc", "src_inv", nil); !svcCodeIs(err, ingest.CodeRunOpen) {
		t.Errorf("a second start of the source that waits: %v", err)
	}
	other, err := s.Start(e.ctx, "svc", "other", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(other); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("a run of another source while this one waits: %+v %v", d.res, d.err)
	}
	if got := ended.succeeded(); got != 1 {
		t.Errorf("the hook that follows an apply was told of %d runs that succeeded, not 1 (the other source)", got)
	}
	before := e.svcHead(e.kg.ID).Rows
	if err := s.Confirm(e.ctx, no+1000); !svcCodeIs(err, kernel.CodeNotFound) {
		t.Errorf("a confirm of a run that is not there: %v", err)
	}
	if err := s.Confirm(e.ctx, other); !svcCodeIs(err, ingest.CodeRunStage) {
		t.Errorf("a confirm of a run that is over: %v", err)
	}
	if err := s.Confirm(e.ctx, no); err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the confirmed run came out as %+v: %v", d.res, d.err)
	}
	after, err := s.Get(e.ctx, no)
	if err != nil || after.Stage != string(ingest.RunSucceeded) || after.Report.Diff.Rows != run.Report.Diff.Rows || after.Report.Diff.Fingerprint == "" {
		t.Fatalf("the confirmed run: %+v %v", after, err)
	}
	if rows := e.svcHead(e.kg.ID).Rows; rows <= before {
		t.Errorf("the KG has %d rows after the confirm, not more than %d", rows, before)
	}
	if got := ended.succeeded(); got != 2 {
		t.Errorf("the hook that follows an apply was told of %d runs that succeeded after the confirm, not 2", got)
	}
	if err := s.Confirm(e.ctx, no); !svcCodeIs(err, ingest.CodeRunStage) {
		t.Errorf("a second confirm: %v", err)
	}
}

// [REQ-416]
// A confirm applies only the difference that was shown. When the KG is not what it was while the run waited, the run computes again,
// does not apply, and waits with the new difference, saying that it changed; confirming that applies it.
func TestRvwAConfirmThatFindsAnotherDifferenceShowsItAgain(t *testing.T) {
	e := svcOpen(t)
	rd := e.svcDefine()
	s, _ := e.svcService("srv-a", nil)
	first, err := s.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(first); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the first run: %+v %v", d.res, d.err)
	}
	rd.texts["ds_vms"] = "{\"uuid\":\"u-1\",\"name\":\"vm one renamed\"}\n{\"uuid\":\"u-2\",\"name\":\"vm two\"}\n"
	no, err := s.StartApply(e.ctx, "svc", "src_inv", nil, ingest.ApplyAfterConfirmation)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.Left != ingest.LeftAwaiting {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	shown, _ := s.Get(e.ctx, no)
	if shown.Report.Diff.Rows == 0 || shown.Report.Diff.RetiredObjects != 0 {
		t.Fatalf("the difference shown: %+v", shown.Report.Diff)
	}
	head := e.svcHead(e.kg.ID)
	// the KG moves while the run waits: the stored hash of the objects of a type is not what it was
	vm := rhsTypeNo(t, e.reg, "VirtualMachine")
	kgNo := e.svcInt(`SELECT kg_no FROM kg_catalog WHERE kg_id = $1`, e.kg.ID.String())
	e.svcExec(fmt.Sprintf(`UPDATE s_%d.t_%d SET content_hash = '\x01'::bytea || content_hash`, kgNo, vm))
	if err := s.Confirm(e.ctx, no); err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.Left != ingest.LeftAwaiting {
		t.Fatalf("the confirm of a difference that changed came out as %+v: %v", d.res, d.err)
	}
	again, _ := s.Get(e.ctx, no)
	if again.Stage != string(ingest.RunAwaitingConfirmation) || again.Review.Round != 2 || !again.Review.Changed {
		t.Fatalf("the run after a confirm that found another difference: %+v", again)
	}
	if now := e.svcHead(e.kg.ID); now.Rows != head.Rows || now.Sum != head.Sum {
		t.Error("a difference that was not the one shown was applied")
	}
	if err := s.Confirm(e.ctx, no); err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run confirmed twice came out as %+v: %v", d.res, d.err)
	}
}

// [REQ-492] [REQ-416]
// A discard ends the run with nothing written and its source free; a cancel does the same as canceled; a run that waits longer than the
// limit ends as canceled; a server that starts again does not drive a run that waits, which stays where it is.
func TestRvwADiscardACancelAndTheLimitEndTheWait(t *testing.T) {
	e := svcOpen(t)
	e.svcDefine()
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.ReviewLimit = time.Hour })
	wait := func() int64 {
		t.Helper()
		no, err := s.StartApply(e.ctx, "svc", "src_inv", nil, ingest.ApplyAfterConfirmation)
		if err != nil {
			t.Fatal(err)
		}
		if d := e.svcAwait(no); d.err != nil || d.res.Left != ingest.LeftAwaiting {
			t.Fatalf("the run came out as %+v: %v", d.res, d.err)
		}
		return no
	}
	no := wait()
	again, _ := e.svcService("srv-b", nil)
	if taken, err := again.TakeOver(e.ctx); err != nil || len(taken) != 0 {
		t.Fatalf("a server that starts drove %v (%v) a run that waits", taken, err)
	}
	if err := s.Discard(e.ctx, no); err != nil {
		t.Fatal(err)
	}
	run, _ := s.Get(e.ctx, no)
	if run.Stage != string(ingest.RunDiscarded) || run.End.Code != string(ingest.CodeRunDiscarded) || e.svcHead(e.kg.ID).Rows != 0 {
		t.Fatalf("the run discarded: %+v", run)
	}
	if err := s.Discard(e.ctx, no); !svcCodeIs(err, ingest.CodeRunStage) {
		t.Errorf("a discard of a run that is over: %v", err)
	}
	no = wait()
	if err := s.Cancel(e.ctx, no); err != nil {
		t.Fatal(err)
	}
	if run, _ = s.Get(e.ctx, no); run.Stage != string(ingest.RunCanceled) || run.End.Code != string(ingest.CodeRunCanceled) {
		t.Fatalf("the run canceled while it waited: %+v", run)
	}
	no = wait()
	short, _ := e.svcService("srv-c", func(c *ingestsvc.Config) { c.ReviewLimit = 50 * time.Millisecond })
	time.Sleep(120 * time.Millisecond)
	if n, err := short.ExpireReviews(e.ctx); err != nil || n < 1 {
		t.Fatalf("the reviews that waited too long: %d %v", n, err)
	}
	if run, _ = s.Get(e.ctx, no); run.Stage != string(ingest.RunCanceled) || run.End.Code != string(ingest.CodeReviewExpired) {
		t.Fatalf("the run that waited too long: %+v", run)
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run WHERE stage NOT IN ('discarded', 'canceled')`); n != 0 {
		t.Errorf("%d runs are not over", n)
	}
}

// [REQ-118] [REQ-416]
// A dataset whose received shape no longer has a column the definition declares is not read (shape_changed), so the safeguards find the
// run incomplete: a run applied automatically stops at it, and a run applied after the review shows it with its reasons and applies, once
// confirmed, what was read.
func TestRvwAChangedShapeIsFoundByTheSafeguardsAndShownInTheReview(t *testing.T) {
	e := svcOpen(t)
	rd := e.svcDefine()
	rd.texts["ds_servers"] = "asset_id,manufacturer,rack_tag\nSV1,Zorvane,RK1\nSV2,Zorvane,RK2\n"
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.Guards = func(accept []string) ingest.Guard {
			policy, err := ingest.ServicePolicy(accept)
			if err != nil {
				t.Error(err)
			}
			return &ingest.Safeguard{Policy: policy, Live: e.store}
		}
	})
	no, err := s.Start(e.ctx, "svc", "src_inv", []string{ingest.GuardFirstApply})
	if err != nil {
		t.Fatal(err)
	}
	d := e.svcAwait(no)
	run, _ := s.Get(e.ctx, no)
	if d.err != nil || run.Stage != string(ingest.RunCanceled) || run.End.Code != string(ingest.CodeGuardStop) || e.svcHead(e.kg.ID).Rows != 0 {
		t.Fatalf("the run with a shape that changed: %+v %+v", run.Stage, d)
	}
	incomplete := false
	for _, g := range run.Guard {
		incomplete = incomplete || (g.Code == ingest.GuardIncomplete && g.Stop && g.LeftOut == 1)
	}
	shape := 0
	for _, p := range run.Report.Problems {
		if p.Code == ingest.ProblemShapeChanged {
			shape = p.Count
		}
	}
	if !incomplete || shape == 0 {
		t.Fatalf("the reasons %+v and the problems %+v of a dataset that was not read", run.Guard, run.Report.Problems)
	}
	no, err = s.StartApply(e.ctx, "svc", "src_inv", nil, ingest.ApplyAfterConfirmation)
	if err != nil {
		t.Fatal(err)
	}
	if d = e.svcAwait(no); d.err != nil || d.res.Left != ingest.LeftAwaiting {
		t.Fatalf("the run to be reviewed: %+v %v", d.res, d.err)
	}
	run, _ = s.Get(e.ctx, no)
	reasons := map[string]bool{}
	for _, g := range run.Guard {
		reasons[g.Code] = g.Stop
	}
	if !reasons[ingest.GuardIncomplete] || !reasons[ingest.GuardFirstApply] || e.svcHead(e.kg.ID).Rows != 0 {
		t.Fatalf("the review shows the reasons %v", reasons)
	}
	if err := s.Confirm(e.ctx, no); err != nil {
		t.Fatal(err)
	}
	if d = e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded || e.svcHead(e.kg.ID).Rows == 0 {
		t.Fatalf("the confirmed run: %+v %v", d.res, d.err)
	}
}
