package ingestsvc_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// svcFailStore is the record of runs with errors put in its way: by the name of a call, for every run ("Name") or for one ("Name:no").
type svcFailStore struct {
	ingestsvc.Store
	mu   sync.Mutex
	fail map[string]error
}

func (f *svcFailStore) svcFail(call string, no int64, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if no != 0 {
		call = fmt.Sprintf("%s:%d", call, no)
	}
	f.fail[call] = err
}

func (f *svcFailStore) svcErr(call string, no int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail[fmt.Sprintf("%s:%d", call, no)]; err != nil {
		return err
	}
	return f.fail[call]
}

func (f *svcFailStore) RunState(ctx context.Context, no int64) (ingest.RunState, error) {
	if err := f.svcErr("RunState", no); err != nil {
		return ingest.RunState{}, err
	}
	return f.Store.RunState(ctx, no)
}

func (f *svcFailStore) RenewRun(ctx context.Context, l ingest.RunLease) error {
	if err := f.svcErr("RenewRun", l.No); err != nil {
		return err
	}
	return f.Store.RenewRun(ctx, l)
}

func (f *svcFailStore) EndRunEmptied(ctx context.Context, l ingest.RunLease, end ingest.RunEnd) error {
	if err := f.svcErr("EndRunEmptied", l.No); err != nil {
		return err
	}
	return f.Store.EndRunEmptied(ctx, l, end)
}

func (f *svcFailStore) ListRuns(ctx context.Context, rf ingest.RunFilter) ([]ingest.RunRecord, error) {
	if err := f.svcErr("ListRuns", 0); err != nil {
		return nil, err
	}
	return f.Store.ListRuns(ctx, rf)
}

func (f *svcFailStore) PutSource(ctx context.Context, kg graph.KGID, source string, datasets []string) (int64, error) {
	if err := f.svcErr("PutSource", 0); err != nil {
		return 0, err
	}
	return f.Store.PutSource(ctx, kg, source, datasets)
}

func (f *svcFailStore) SourcesOf(ctx context.Context, kg graph.KGID) (map[string]int64, error) {
	if err := f.svcErr("SourcesOf", 0); err != nil {
		return nil, err
	}
	return f.Store.SourcesOf(ctx, kg)
}

func (f *svcFailStore) OpenRunAsked(ctx context.Context, open ingest.RunOpen, accept []string) (ingest.RunLease, error) {
	if err := f.svcErr("OpenRunAsked", 0); err != nil {
		return ingest.RunLease{}, err
	}
	return f.Store.OpenRunAsked(ctx, open, accept)
}

func (f *svcFailStore) RunsToTakeOver(ctx context.Context, owner string) ([]int64, error) {
	if err := f.svcErr("RunsToTakeOver", 0); err != nil {
		return nil, err
	}
	return f.Store.RunsToTakeOver(ctx, owner)
}

func (f *svcFailStore) ReadRun(ctx context.Context, no int64) (ingest.RunRecord, error) {
	if err := f.svcErr("ReadRun", no); err != nil {
		return ingest.RunRecord{}, err
	}
	return f.Store.ReadRun(ctx, no)
}

// svcLog is a log the test reads.
type svcLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *svcLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *svcLog) svcText() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

var svcBroken = kernel.Errorf(kernel.CodeInternal, "the database said no")

// [REQ-712] [REQ-713]
// What the record of runs refuses on the way of a start or a list is the error of the call, and no run is opened; a start refused as
// the source has a run that is not over, when that run ended in the meantime, is refused without a run to name.
func TestSvcWhatTheRecordRefusesOnTheWayOfAStartIsTheErrorOfTheStart(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("src_s")
	var fail *svcFailStore
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		fail = &svcFailStore{Store: c.Store, fail: map[string]error{}}
		c.Store = fail
		c.Poll = 0
	})
	for _, call := range []string{"PutSource", "SourcesOf", "OpenRunAsked"} {
		fail.svcFail(call, 0, svcBroken)
		if _, err := s.Start(e.ctx, "svc", "src_s", nil); err != svcBroken {
			t.Errorf("a start whose %s failed: %v", call, err)
		}
		fail.svcFail(call, 0, nil)
	}
	fail.svcFail("OpenRunAsked", 0, kernel.Errorf(ingest.CodeRunOpen, "a run that ended in the meantime"))
	_, err := s.Start(e.ctx, "svc", "src_s", nil)
	if _, named := ingestsvc.ExistingRun(err); !svcCodeIs(err, ingest.CodeRunOpen) || named {
		t.Errorf("a start refused for a run that ended in the meantime: %v", err)
	}
	fail.svcFail("ListRuns", 0, svcBroken)
	if _, err := s.List(e.ctx, ingestsvc.Filter{}); err != svcBroken {
		t.Errorf("a list whose read failed: %v", err)
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run`); n != 0 {
		t.Errorf("%d runs were opened", n)
	}
}

// [REQ-713] [REQ-714]
// The take-over says why it stopped when the record of runs refuses to list or read a run, in its answer or in the log of a take-over
// in the background; a closed service takes over nothing and drives nothing, and a run it already drives is not taken twice.
func TestSvcATakeOverThatTheRecordRefusesSaysWhy(t *testing.T) {
	e := svcOpen(t)
	rd := e.svcDefineSmall("src_s")
	gate := rd.svcHold()
	log := &svcLog{}
	var fail *svcFailStore
	a, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		fail = &svcFailStore{Store: c.Store, fail: map[string]error{}}
		c.Store = fail
		c.Log = slog.New(slog.NewTextHandler(log, nil))
	})
	no, err := a.Start(e.ctx, "svc", "src_s", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-rd.entered
	if taken, err := a.TakeOver(e.ctx); err != nil || len(taken) != 0 {
		t.Errorf("a run the service drives was taken over again: %v %v", taken, err)
	}
	fail.svcFail("RunsToTakeOver", 0, svcBroken)
	if _, err := a.TakeOver(e.ctx); err != svcBroken {
		t.Errorf("a take-over whose list failed: %v", err)
	}
	a.Resume()
	svcEventually(t, "the take-over in the background did not say why it stopped", func() bool {
		return strings.Contains(log.svcText(), "could not take over every run")
	})
	close(gate)
	e.svcAwait(no)
	left := svcOpenRun(t, e, "src_l", "srv-b")
	e.svcExec(`UPDATE sync_run SET lease_until = NULL WHERE run_no = $1`, left.No)
	fail.svcFail("RunsToTakeOver", 0, nil)
	fail.svcFail("ReadRun", left.No, svcBroken)
	if _, err := a.TakeOver(e.ctx); err != svcBroken {
		t.Errorf("a take-over whose read of a run failed: %v", err)
	}
	fail.svcFail("ReadRun", left.No, nil)
	fail.svcFail("EndRunEmptied", left.No, kernel.Errorf(ingest.CodeRunLeaseLost, "another server took it"))
	if taken, err := a.TakeOver(e.ctx); err != nil || len(taken) != 0 {
		t.Errorf("a run without definitions that another server took while it was ended: %v %v", taken, err)
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run WHERE run_no = $1 AND ended_at IS NULL`, left.No); n != 1 {
		t.Error("the run another server took was ended")
	}
	if err := a.Close(time.Second); err != nil {
		t.Fatal(err)
	}
	a.Resume()
	e.svcDefineSmall("src_l")
	if _, err := a.TakeOver(e.ctx); !svcCodeIs(err, ingestsvc.CodeServiceClosed) {
		t.Errorf("a take-over on a closed service: %v", err)
	}
}

// svcStopGuard stops every run before its apply with the reason code it is given, and keeps what was accepted.
type svcStopGuard struct {
	code     string
	accepted []string
}

func (g *svcStopGuard) Judge(context.Context, ingest.RunReport) (ingest.GuardVerdict, error) {
	return ingest.GuardVerdict{Stop: true, Code: g.code}, nil
}

// svcFailSetup is a setup whose Close fails.
type svcFailSetup struct{ ingestsvc.Setup }

func (u svcFailSetup) Close() error { return svcBroken }

type svcFailClose struct{ ingestsvc.Sources }

func (s svcFailClose) Begin(ctx context.Context) (ingestsvc.Setup, error) {
	u, err := s.Sources.Begin(ctx)
	return svcFailSetup{u}, err
}

// [REQ-712]
// The safeguards a start accepts are given to the guard of its run, which may stop the run before its apply: the run ends as canceled
// with the guard's code (ADR-0129 decision 10). What a run read by that cannot be closed is said in the log.
func TestSvcTheSafeguardsAStartAcceptsAreGivenToTheGuardOfItsRun(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("src_s")
	log := &svcLog{}
	guard := &svcStopGuard{code: "guard_test_stop"}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.Guards = func(accept []string) ingest.Guard {
			guard.accepted = accept
			return guard
		}
		c.Sources = svcFailClose{c.Sources}
		c.Log = slog.New(slog.NewTextHandler(log, nil))
	})
	no, err := s.Start(e.ctx, "svc", "src_s", []string{"mass_loss", "first_apply"})
	if err != nil {
		t.Fatal(err)
	}
	d := e.svcAwait(no)
	if d.res.End.Stage != ingest.RunCanceled || d.res.End.Code != guard.code || strings.Join(guard.accepted, ",") != "first_apply,mass_loss" {
		t.Fatalf("the run the guard stopped came out as %+v, the guard was given %v", d.res, guard.accepted)
	}
	svcEventually(t, "the log does not say that what the run read by did not close", func() bool {
		return strings.Contains(log.svcText(), "did not close what a run read by")
	})
	if e.svcHead(e.kg.ID).Rows != 0 {
		t.Error("the run the guard stopped applied something")
	}
}

// [REQ-713]
// A run that waits for a place and is canceled is ended only when its record can be read and ended: when its state cannot be read, or
// ending it fails, it goes on waiting (the runner takes the cancel once it has a place), and when another server took it, it is left to
// that server. A lease that cannot be renewed while a run waits is said in the log.
func TestSvcARunThatWaitsAndIsCanceledIsEndedOnlyWhenItsRecordAllows(t *testing.T) {
	e := svcOpen(t)
	var readers []*svcReader
	for i := 0; i < ingestsvc.MaxRunning+3; i++ {
		rd := e.svcDefineSmall(fmt.Sprintf("src_%d", i))
		rd.svcHold()
		readers = append(readers, rd)
	}
	log := &svcLog{}
	var fail *svcFailStore
	s, stop := e.svcService("srv-a", func(c *ingestsvc.Config) {
		fail = &svcFailStore{Store: c.Store, fail: map[string]error{}}
		c.Store = fail
		c.Log = slog.New(slog.NewTextHandler(log, nil))
	})
	var nos []int64
	for i := 0; i < ingestsvc.MaxRunning+3; i++ {
		no, err := s.Start(e.ctx, "svc", fmt.Sprintf("src_%d", i), nil)
		if err != nil {
			t.Fatal(err)
		}
		nos = append(nos, no)
		if i < ingestsvc.MaxRunning {
			<-readers[i].entered // the first four hold the places before the others start
		}
	}
	unread, lost, unended := nos[ingestsvc.MaxRunning], nos[ingestsvc.MaxRunning+1], nos[ingestsvc.MaxRunning+2]
	fail.svcFail("RunState", unread, svcBroken)
	fail.svcFail("RenewRun", unread, svcBroken)
	fail.svcFail("EndRunEmptied", lost, kernel.Errorf(ingest.CodeRunLeaseLost, "another server took it"))
	fail.svcFail("EndRunEmptied", unended, svcBroken)
	for _, no := range []int64{unread, lost, unended} {
		if err := s.Cancel(e.ctx, no); err != nil {
			t.Fatal(err)
		}
	}
	if d := e.svcAwait(lost); d.res.Left != ingest.LeftLeaseLost {
		t.Errorf("a waiting run another server took came out as %+v", d.res)
	}
	svcEventually(t, "the log does not say that a lease was not renewed", func() bool {
		return strings.Contains(log.svcText(), "could not renew the lease of a waiting run")
	})
	stop()
	for _, no := range append(nos[:ingestsvc.MaxRunning:ingestsvc.MaxRunning], unread, unended) {
		if d := e.svcAwait(no); d.res.Left != ingest.LeftShutdown {
			t.Errorf("the run %d came out as %+v", no, d.res)
		}
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run WHERE ended_at IS NULL`); n != int64(len(nos)) {
		t.Errorf("%d runs are not ended, not %d", n, len(nos))
	}
}

// svcBadIDs gives ids that are not ids.
type svcBadIDs struct{}

func (svcBadIDs) Next(string) string { return "Not An Id" }

// svcMissOnce does not find the KG main the first time it is asked, as when another start makes it at the same moment.
type svcMissOnce struct {
	ingestsvc.KGs
	missed bool
}

func (m *svcMissOnce) GetKG(ctx context.Context, ref string) (graph.KG, error) {
	if !m.missed && ref == graph.MainAlias {
		m.missed = true
		return graph.KG{}, kernel.Errorf(graph.CodeKGNotFound, "no KG %q yet", ref)
	}
	return m.KGs.GetKG(ctx, ref)
}

// [REQ-712]
// The KG main is made once: a start that does not find it and then finds it made by another start uses that one, and a start whose
// id of the KG cannot be made makes none.
func TestSvcMainIsMadeOnceAndNotWithoutAnID(t *testing.T) {
	e := svcOpenEmpty(t)
	e.svcDefineSmall("src_s").svcHold()
	bad, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.IDs = svcBadIDs{} })
	if _, err := bad.Start(e.ctx, graph.MainAlias, "src_s", nil); !svcCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a start whose id of the KG cannot be made: %v", err)
	}
	id, err := kernel.ParseID[graph.KGKind]("kg-00000000000000ma")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.kgs.CreateKG(e.ctx, graph.KG{ID: id, Name: graph.MainAlias, Role: graph.RoleProduction, State: graph.StateBuilding,
		DefinitionSetHash: e.reg.Hash(), CreatedAt: svcT0}); err != nil {
		t.Fatal(err)
	}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.KGs = &svcMissOnce{KGs: c.KGs} })
	no, err := s.Start(e.ctx, graph.MainAlias, "src_s", nil)
	if err != nil {
		t.Fatal(err)
	}
	if run, err := s.Get(e.ctx, no); err != nil || run.KG != id.String() {
		t.Errorf("the run is not of the KG main there was: %+v %v", run, err)
	}
	if n := e.svcInt(`SELECT count(*) FROM kg_catalog`); n != 1 {
		t.Errorf("%d KGs, not one main", n)
	}
}

// [REQ-1424]
// A service with a retake tick takes the runs it left over again, and a try that fails says why in the log, with the cause the way every run does (ADR-0238).
func TestSvcTheRunsThatWereLeftAreTakenOverAgainAndATryThatFailsSaysItsCause(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("src_s")
	log := &svcLog{}
	var fail *svcFailStore
	a, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		fail = &svcFailStore{Store: c.Store, fail: map[string]error{}}
		c.Store = fail
		c.Log = slog.New(slog.NewTextHandler(log, nil))
		c.RetakeTick = 10 * time.Millisecond
	})
	fail.svcFail("RunsToTakeOver", 0, kernel.Errorf(kernel.CodeInternal, "the database said no, password=hunter2-secret"))
	a.Resume()
	svcEventually(t, "no try to take the left runs over again said why it failed", func() bool {
		text := log.svcText()
		return strings.Contains(text, "take over again the runs that were left") && strings.Contains(text, "the database said no")
	})
	if strings.Contains(log.svcText(), "hunter2-secret") {
		t.Errorf("the log has the password:\n%s", log.svcText())
	}
	if err := a.Close(time.Second); err != nil {
		t.Fatal(err)
	}
}
