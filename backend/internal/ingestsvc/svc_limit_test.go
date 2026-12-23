package ingestsvc_test

import (
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// [REQ-713] [REQ-714] [REQ-414]
// A server drives four runs at once. A fifth start opens its run, which waits for a place with its lease renewed and reads nothing; a
// cancel while it waits ends it as canceled without a read, and a run that waits takes the place of a run that ended. A server that
// goes down leaves the runs it drives where they are, none of them ended.
func TestSvcBeyondFourRunsAStartWaitsForAPlace(t *testing.T) {
	e := svcOpen(t)
	var readers []*svcReader
	for i := 0; i < ingestsvc.MaxRunning+3; i++ {
		rd := e.svcDefineSmall(fmt.Sprintf("src_%d", i))
		rd.svcHold()
		readers = append(readers, rd)
	}
	log := &svcLog{}
	s, stop := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Log = slog.New(slog.NewTextHandler(log, nil)) })
	var nos []int64
	for i := 0; i <= ingestsvc.MaxRunning; i++ {
		no, err := s.Start(e.ctx, "svc", fmt.Sprintf("src_%d", i), nil)
		if err != nil {
			t.Fatal(err)
		}
		nos = append(nos, no)
		if i < ingestsvc.MaxRunning {
			<-readers[i].entered // the first four hold the places before the fifth starts
		}
	}
	waiting := nos[ingestsvc.MaxRunning]
	var first time.Time
	if err := e.admin.QueryRowContext(e.ctx, `SELECT lease_until FROM sync_run WHERE run_no = $1`, waiting).Scan(&first); err != nil {
		t.Fatal(err)
	}
	svcEventually(t, "the lease of the run that waits is not renewed", func() bool {
		return e.svcInt(`SELECT count(*) FROM sync_run WHERE run_no = $1 AND lease_until > $2`, waiting, first) > 0
	})
	if n := readers[ingestsvc.MaxRunning].svcReads(); n != 0 {
		t.Fatalf("the fifth run read %d times while four ran", n)
	}
	if err := s.Cancel(e.ctx, waiting); err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(waiting); d.res.End.Stage != ingest.RunCanceled || d.res.End.Code != string(ingest.CodeRunCanceled) || readers[ingestsvc.MaxRunning].svcReads() != 0 {
		t.Fatalf("the run canceled while it waits came out as %+v", d.res)
	}
	sixth, err := s.Start(e.ctx, "svc", fmt.Sprintf("src_%d", ingestsvc.MaxRunning+1), nil)
	if err != nil {
		t.Fatal(err)
	}
	// the service says that a run waits for a place once it has found none free, and from then on the run reads nothing until one is
	held := fmt.Sprintf("msg=\"praxium holds a run until fewer runs are driven\" run=%d ", sixth)
	svcEventually(t, "the sixth run does not wait for a place", func() bool { return strings.Contains(log.svcText(), held) })
	// its lease is renewed only while it waits: ten renewals later it still waits and has read nothing
	var lease time.Time
	renewals := -1
	svcEventually(t, "the lease of the sixth run is not renewed while it waits", func() bool {
		var until time.Time
		if err := e.admin.QueryRowContext(e.ctx, `SELECT lease_until FROM sync_run WHERE run_no = $1`, sixth).Scan(&until); err != nil {
			t.Fatal(err)
		}
		if until.After(lease) {
			lease, renewals = until, renewals+1
		}
		return renewals >= 10 || readers[ingestsvc.MaxRunning+1].svcReads() != 0
	})
	if n := readers[ingestsvc.MaxRunning+1].svcReads(); n != 0 {
		t.Fatalf("the sixth run read %d times while four ran", n)
	}
	readers[0].mu.Lock()
	close(readers[0].gate)
	readers[0].mu.Unlock()
	if d := e.svcAwait(nos[0]); d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the first run came out as %+v: %v", d.res, d.err)
	}
	<-readers[ingestsvc.MaxRunning+1].entered
	seventh, err := s.Start(e.ctx, "svc", fmt.Sprintf("src_%d", ingestsvc.MaxRunning+2), nil)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	for _, no := range append(nos[1:ingestsvc.MaxRunning:ingestsvc.MaxRunning], sixth, seventh) {
		if d := e.svcAwait(no); d.res.Left != ingest.LeftShutdown || d.res.End.Stage != "" {
			t.Errorf("the run %d of the server that went down came out as %+v", no, d.res)
		}
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run WHERE ended_at IS NULL AND stage = 'receiving'`); n != ingestsvc.MaxRunning+1 {
		t.Errorf("%d runs are left where they were, not %d", n, ingestsvc.MaxRunning+1)
	}
	if n := readers[ingestsvc.MaxRunning+2].svcReads(); n != 0 {
		t.Errorf("the run that waited when the server went down read %d times", n)
	}
}

// [REQ-713]
// A cancel asked on another server of the same database is kept in the record of runs, and the server that drives the run sees it and
// ends the run as canceled; a cancel on the server that drives the run is told at once. Close waits for the runs at most the time it
// is given.
func TestSvcACancelAskedOnAnotherServerIsSeenByTheOneThatDrivesTheRun(t *testing.T) {
	e := svcOpen(t)
	rd := e.svcDefine()
	rd.svcHold()
	a, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Poll = 50 * time.Millisecond })
	b, _ := e.svcService("srv-b", nil)
	no, err := a.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-rd.entered
	if err := b.Cancel(e.ctx, no); err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.res.End.Stage != ingest.RunCanceled || d.res.End.Code != string(ingest.CodeRunCanceled) {
		t.Fatalf("the run canceled on another server came out as %+v: %v", d.res, d.err)
	}
	run, err := b.Get(e.ctx, no)
	if err != nil || run.Stage != string(ingest.RunCanceled) || run.CancelAskedAt.IsZero() {
		t.Fatalf("the canceled run is read as %+v: %v", run, err)
	}
	small := e.svcDefineSmall("src_s")
	small.svcHold()
	hold, reached := make(chan struct{}), make(chan struct{}, 1)
	c, _ := e.svcService("srv-c", func(c *ingestsvc.Config) {
		c.Poll = time.Hour
		done := c.Done
		c.Done = func(no int64, res ingest.FlowResult, err error) {
			reached <- struct{}{}
			<-hold
			done(no, res, err)
		}
	})
	local, err := c.Start(e.ctx, "svc", "src_s", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-small.entered
	if err := c.Cancel(e.ctx, local); err != nil {
		t.Fatal(err)
	}
	<-reached
	if err := c.Close(50 * time.Millisecond); err == nil {
		t.Error("Close did not say that a run had not come back")
	}
	close(hold)
	if d := e.svcAwait(local); d.res.End.Stage != ingest.RunCanceled {
		t.Errorf("the run canceled on its own server came out as %+v", d.res)
	}
}
