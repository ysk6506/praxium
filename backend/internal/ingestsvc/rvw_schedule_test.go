package ingestsvc_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// rvwScheduled is a small source whose definition has a schedule.
func (e *svcEnv) rvwScheduled(id, schedule string) {
	e.t.Helper()
	src, m := svcSmallSource(id)
	src = strings.Replace(src, `"adapter":"file",`, `"adapter":"file","schedule":`+schedule+`,`, 1)
	e.src.svcAdd(svcPlan(e.t, e.reg, src, m), svcSmallRows(id))
}

// [REQ-121] [REQ-124] [REQ-416]
// A source whose definition has a schedule is run by the server when its newest run began longer ago than the interval and none of its
// runs is going on, and not before; a schedule that is after_review waits for a person; a run that a schedule starts and a safeguard
// stops waits for a person and is applied when confirmed; a source with no schedule or a disabled one is never started by it; the
// source tells when its next run is due.
func TestRvwASourceWithAScheduleIsRunWhenItIsDue(t *testing.T) {
	e := svcOpen(t)
	e.rvwScheduled("sch", `{"every":"1h"}`)
	e.svcDefineSmall("plain")
	clock := kernel.NewManualClock(svcT0)
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.Clock, c.ScheduleKG = clock, "svc"
		c.Guards = func(accept []string) ingest.Guard {
			policy, err := ingest.ServicePolicy(accept)
			if err != nil {
				t.Error(err)
			}
			return &ingest.Safeguard{Policy: policy, Live: e.store}
		}
	})
	started, err := s.RunSchedules(e.ctx)
	if err != nil || !slices.Equal(started, []string{"sch"}) {
		t.Fatalf("the first look started %v (%v)", started, err)
	}
	// the first run of a source is stopped by the safeguards; a run nobody watches waits for a person
	var no int64
	svcEventually(t, "the run of the schedule waits", func() bool {
		recs, _ := s.List(e.ctx, ingestsvc.Filter{Source: "sch"})
		if len(recs.Runs) == 1 && recs.Runs[0].Stage == string(ingest.RunAwaitingConfirmation) {
			no = recs.Runs[0].ID
			return true
		}
		return false
	})
	run, _ := s.Get(e.ctx, no)
	if run.Trigger != ingest.TriggerSchedule || run.Review.Round != 1 || len(run.Guard) == 0 || !run.Guard[0].Stop || e.svcHead(e.kg.ID).Rows != 0 {
		t.Fatalf("the run a schedule started: %+v", run)
	}
	clock.Advance(2 * time.Hour)
	if started, err = s.RunSchedules(e.ctx); err != nil || len(started) != 0 {
		t.Fatalf("a look while the run waits started %v (%v)", started, err)
	}
	if err := s.Confirm(e.ctx, no); err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		// the first await was of the pause; the next of the run itself
		if d = e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
			t.Fatalf("the confirmed run: %+v %v", d.res, d.err)
		}
	}
	if e.svcHead(e.kg.ID).Rows == 0 {
		t.Error("the confirmed run applied nothing")
	}
	infos, err := s.Source(e.ctx, "sch")
	if err != nil || infos.Schedule == nil || infos.Schedule.Every != time.Hour || infos.Schedule.Apply != "auto" || infos.Schedule.Paused || infos.Schedule.NextAt.IsZero() || infos.LastRun == nil {
		t.Fatalf("the source tells its schedule: %+v %v", infos.Schedule, err)
	}
	if plain, _ := s.Source(e.ctx, "plain"); plain.Schedule != nil {
		t.Errorf("a source with no schedule has %+v", plain.Schedule)
	}
	// not due until the interval has passed since the newest run began
	clock.Set(infos.LastRun.StartedAt) // the record's own time, set by the database
	if started, _ = s.RunSchedules(e.ctx); len(started) != 0 {
		t.Fatalf("a run was started %v before the interval was over", started)
	}
	clock.Set(infos.LastRun.StartedAt.Add(2 * time.Hour))
	if started, _ = s.RunSchedules(e.ctx); !slices.Equal(started, []string{"sch"}) {
		t.Fatalf("a run was not started when due: %v", started)
	}
	svcEventually(t, "the second run is over", func() bool {
		recs, _ := s.List(e.ctx, ingestsvc.Filter{Source: "sch"})
		return len(recs.Runs) == 2 && ingestsvc.StageOver(recs.Runs[0].Stage)
	})
	if n := e.svcInt(`SELECT count(*) FROM sync_run WHERE trigger_kind = 'schedule'`); n != 2 {
		t.Errorf("%d runs say a schedule started them, not 2", n)
	}
}

// [REQ-121] [REQ-124]
// A schedule that after_review applies waits for a person, and a schedule whose runs come to nothing three times in a row is paused
// until a person runs the source.
func TestRvwAScheduleOfRunsThatComeToNothingIsPaused(t *testing.T) {
	e := svcOpen(t)
	e.rvwScheduled("sch", `{"every":"1m","apply":"after_review"}`)
	clock := kernel.NewManualClock(svcT0)
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Clock, c.ScheduleKG = clock, "svc" })
	for i := 1; i <= ingestsvc.SchedulePause; i++ {
		clock.Advance(time.Hour)
		if started, err := s.RunSchedules(e.ctx); err != nil || len(started) != 1 {
			t.Fatalf("look %d started %v (%v)", i, started, err)
		}
		var no int64
		svcEventually(t, fmt.Sprintf("run %d waits", i), func() bool {
			recs, _ := s.List(e.ctx, ingestsvc.Filter{Source: "sch"})
			if len(recs.Runs) == i && recs.Runs[0].Stage == string(ingest.RunAwaitingConfirmation) {
				no = recs.Runs[0].ID
				return true
			}
			return false
		})
		if run, _ := s.Get(e.ctx, no); run.ApplyMode != ingest.ApplyAfterConfirmation {
			t.Fatalf("the run of the schedule is applied %s", run.ApplyMode)
		}
		if err := s.Cancel(e.ctx, no); err != nil { // nobody confirms: the review ends as canceled
			t.Fatal(err)
		}
	}
	clock.Advance(time.Hour)
	if started, _ := s.RunSchedules(e.ctx); len(started) != 0 {
		t.Fatalf("a paused schedule started %v", started)
	}
	info, _ := s.Source(e.ctx, "sch")
	if info.Schedule == nil || !info.Schedule.Paused || !info.Schedule.NextAt.IsZero() {
		t.Fatalf("the source tells its schedule is paused: %+v", info.Schedule)
	}
	no, err := s.Start(e.ctx, "svc", "sch", []string{ingest.GuardFirstApply})
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run of a person: %+v %v", d.res, d.err)
	}
	if info, _ = s.Source(e.ctx, "sch"); info.Schedule.Paused {
		t.Error("a run of a person does not start the schedule again")
	}
}
