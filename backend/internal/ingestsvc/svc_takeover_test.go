package ingestsvc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// svcCutStore and svcCutKGs stop the server (they end the life of its service) once the step named has written a unit: the objects of
// the computation, a chunk of the apply or a bucket of the cleaning.
type svcCutStore struct {
	ingestsvc.Store
	step string
	cut  func()
}

func (c *svcCutStore) PutRecomputed(ctx context.Context, l ingest.RunLease, p ingest.RecomputedPage) error {
	err := c.Store.PutRecomputed(ctx, l, p)
	if c.step == "compute" {
		c.cut()
	}
	return err
}

func (c *svcCutStore) SettleBucket(ctx context.Context, l ingest.RunLease, job ingest.SettleJob, part int) (ingest.SettleStep, error) {
	st, err := c.Store.SettleBucket(ctx, l, job, part)
	if c.step == "settle" {
		c.cut()
	}
	return st, err
}

type svcCutKGs struct {
	ingestsvc.KGs
	step string
	cut  func()
}

func (c *svcCutKGs) ApplyStagedChunk(ctx context.Context, a graph.StagedApply, from graph.StagedProgress) (graph.StagedProgress, error) {
	p, err := c.KGs.ApplyStagedChunk(ctx, a, from)
	if c.step == "apply" {
		c.cut()
	}
	return p, err
}

// svcOutcome is the state hash of the KG (its sum and its rows) and the report a run ended with, as JSON.
func svcOutcome(t *testing.T, e *svcEnv, s *ingestsvc.Service, no int64) (string, string) {
	t.Helper()
	run, err := s.Get(e.ctx, no)
	if err != nil {
		t.Fatal(err)
	}
	if run.Stage != string(ingest.RunSucceeded) {
		t.Fatalf("the run %d is %s: %+v", no, run.Stage, run.End)
	}
	// the change fingerprint hangs on the numbers the new objects and links took from the sequences, in the order they took them, which
	// two runs of the same rows do not share (ADR-0127, the known limits); every other field of the report is held
	if len(run.Report.Diff.Fingerprint) != 12 {
		t.Fatalf("the report of the run %d has no fingerprint: %q", no, run.Report.Diff.Fingerprint)
	}
	run.Report.Diff.Fingerprint = ""
	text, err := json.Marshal(run.Report)
	if err != nil {
		t.Fatal(err)
	}
	h := e.svcHead(e.kg.ID)
	return fmt.Sprintf("%s/%d", h.Sum, h.Rows), string(text)
}

// [REQ-714] [REQ-552]
// A server that goes down while a run computes, applies or cleans leaves the run where it is, not ended; the next server of the same
// name takes it over at once and drives it to the same KG and the same report as a run that was never stopped.
func TestSvcARunLeftInTheMiddleIsTakenOverToTheSameEnd(t *testing.T) {
	ref := svcOpen(t)
	ref.svcDefine()
	rs, _ := ref.svcService("srv-ref", nil)
	refNo, err := rs.Start(ref.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	ref.svcAwait(refNo)
	wantHead, wantReport := svcOutcome(t, ref, rs, refNo)
	for _, step := range []string{"compute", "apply", "settle"} {
		t.Run(step, func(t *testing.T) {
			e := svcOpen(t)
			e.svcDefine()
			var once sync.Once
			var stop context.CancelFunc
			cut := func() { once.Do(func() { stop() }) }
			a, cancel := e.svcService("srv-a", func(c *ingestsvc.Config) {
				c.Store = &svcCutStore{Store: c.Store, step: step, cut: cut}
				c.KGs = &svcCutKGs{KGs: c.KGs, step: step, cut: cut}
			})
			stop = cancel
			no, err := a.Start(e.ctx, "svc", "src_inv", nil)
			if err != nil {
				t.Fatal(err)
			}
			if d := e.svcAwait(no); d.res.Left != ingest.LeftShutdown || d.res.End.Stage != "" {
				t.Fatalf("the run of the server that went down came out as %+v: %v", d.res, d.err)
			}
			if n := e.svcInt(`SELECT count(*) FROM sync_run WHERE run_no = $1 AND ended_at IS NULL AND owner = 'srv-a'`, no); n != 1 {
				t.Fatal("the run is not left where it was, held by the server")
			}
			b, _ := e.svcService("srv-a", nil)
			taken, err := b.TakeOver(e.ctx)
			if err != nil || !slices.Equal(taken, []int64{no}) {
				t.Fatalf("the server of the same name took over %v: %v", taken, err)
			}
			if d := e.svcAwait(no); d.res.End.Stage != ingest.RunSucceeded {
				t.Fatalf("the run taken over came out as %+v: %v", d.res, d.err)
			}
			head, report := svcOutcome(t, e, b, no)
			if head != wantHead || report != wantReport {
				t.Errorf("the run taken over after %s ends at %v\n%s\nnot %v\n%s", step, head, report, wantHead, wantReport)
			}
		})
	}
}

// [REQ-714] [REQ-552]
// When a server starts it takes over at once the runs it held under its name, whatever their lease; another server leaves a run whose
// lease is alive and takes it once the lease ran out. A run that is over and a run of another server that is alive are not touched.
func TestSvcTheSameNameTakesOverAtOnceAndAnotherOnceTheLeaseRanOut(t *testing.T) {
	e := svcOpen(t)
	rd := e.svcDefine()
	e.svcDefineSmall("src_o")
	e.svcDefineSmall("src_e")
	gate := rd.svcHold()
	// the sources are put to the KG first: a source put to it later changes the plans of its runs (D3), and a run taken over then ends
	for _, put := range [][]string{{"src_inv", "ds_places", "ds_servers", "ds_vms"}, {"src_o", "ds_src_o"}, {"src_e", "ds_src_e"}} {
		if _, err := e.store.PutSource(e.ctx, e.kg.ID, put[0], put[1:]); err != nil {
			t.Fatal(err)
		}
	}
	other := svcOpenRun(t, e, "src_o", "srv-d")
	over := svcOpenRun(t, e, "src_e", "srv-a")
	if err := e.store.EndRun(e.ctx, over, ingest.RunEnd{Stage: ingest.RunCanceled}); err != nil {
		t.Fatal(err)
	}
	a, stopA := e.svcService("srv-a", nil)
	no, err := a.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-rd.entered
	stopA()
	if d := e.svcAwait(no); d.res.Left != ingest.LeftShutdown {
		t.Fatalf("the run of the server that went down came out as %+v", d.res)
	}
	c, _ := e.svcService("srv-c", nil)
	if taken, err := c.TakeOver(e.ctx); err != nil || len(taken) != 0 {
		t.Fatalf("another server took over %v while the leases are alive: %v", taken, err)
	}
	b, _ := e.svcService("srv-a", nil)
	taken, err := b.TakeOver(e.ctx)
	if err != nil || !slices.Equal(taken, []int64{no}) {
		t.Fatalf("the server of the same name took over %v: %v", taken, err)
	}
	close(gate)
	if d := e.svcAwait(no); d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run taken over came out as %+v: %v", d.res, d.err)
	}
	if n := e.svcInt(`SELECT attempt FROM sync_run WHERE run_no = $1`, no); n != 2 {
		t.Errorf("the run was held %d times, not twice", n)
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run WHERE run_no IN ($1, $2) AND attempt = 1`, other.No, over.No); n != 2 {
		t.Error("the take-over touched a run of another server or a run that is over")
	}
	e.svcExec(`UPDATE sync_run SET lease_until = now() - interval '1 second' WHERE run_no = $1`, other.No)
	c.Resume()
	if d := e.svcAwait(other.No); d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run whose lease ran out came out as %+v: %v", d.res, d.err)
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run WHERE run_no = $1 AND attempt = 2 AND owner = 'srv-c'`, other.No); n != 1 {
		t.Error("the run whose lease ran out is not the other server's now")
	}
}

// svcOpenRun opens a run of a source held by owner, as a server that drives it would: with the hash of the plans of the sources of the
// KG that the definitions have (the source's own plan when they do not have it).
func svcOpenRun(t *testing.T, e *svcEnv, source, owner string) ingest.RunLease {
	t.Helper()
	if _, err := e.store.PutSource(e.ctx, e.kg.ID, source, []string{"ds_" + source}); err != nil {
		t.Fatal(err)
	}
	nos, err := e.store.SourcesOf(e.ctx, e.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	plans := map[int64]*ingest.Plan{nos[source]: svcPlan(t, e.reg, svcSmallSourceJSON(source), svcSmallMappingJSON(source))}
	e.src.mu.Lock()
	for _, p := range e.src.plans {
		if no, ok := nos[p.Source.ID]; ok {
			plans[no] = p
		}
	}
	e.src.mu.Unlock()
	b, err := ingest.NewPlanBundle(plans)
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.store.OpenRunAsked(e.ctx, ingest.RunOpen{KG: e.kg.ID, Source: source, Owner: owner, Term: ingestsvc.RunTerm, DefinitionSet: b.DefinitionSet()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func svcSmallSourceJSON(id string) string  { s, _ := svcSmallSource(id); return s }
func svcSmallMappingJSON(id string) string { _, m := svcSmallSource(id); return m }

// svcHeldStore says of one run that another server took it between the list and the take.
type svcHeldStore struct {
	ingestsvc.Store
	held int64
}

func (h *svcHeldStore) AcquireRun(ctx context.Context, no int64, owner string, term time.Duration) (ingest.RunLease, error) {
	if no == h.held {
		return ingest.RunLease{}, kernel.Errorf(ingest.CodeRunHeld, "another server took it")
	}
	return h.Store.AcquireRun(ctx, no, owner, term)
}

// [REQ-714]
// A run taken over that cannot be driven by the definitions as they are now ends as failed when nothing of it is applied: with the class
// the assembly says, as config when its source is not in the definitions any more or has no reader. A run that cleans is left where it
// is. A run another server took between the list and the take is passed over.
func TestSvcARunTakenOverThatCannotBeDrivenEndsOrIsLeft(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("src_r")
	r1 := svcOpenRun(t, e, "src_r", "srv-a")
	r2 := svcOpenRun(t, e, "src_k", "srv-a")
	e.svcExec(`UPDATE sync_run SET stage = 'settling' WHERE run_no = $1`, r2.No)
	r3 := svcOpenRun(t, e, "src_h", "srv-a")
	e.src.mu.Lock()
	e.src.beginErr = svcClassed{class: ingest.EndTransient}
	e.src.mu.Unlock()
	b, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Store = &svcHeldStore{Store: c.Store, held: r3.No} })
	if taken, err := b.TakeOver(e.ctx); err != nil || len(taken) != 0 {
		t.Fatalf("runs that cannot be driven were taken: %v %v", taken, err)
	}
	if d := e.svcAwait(r1.No); d.res.End.Stage != ingest.RunFailed || d.res.End.Class != ingest.EndTransient {
		t.Errorf("a run whose assembly failed came out as %+v", d.res)
	}
	if d := e.svcAwait(r2.No); d.res.Left != ingest.LeftStuck {
		t.Errorf("a run that cleans came out as %+v", d.res)
	}
	got, err := b.Get(e.ctx, r1.No)
	if err != nil || got.Stage != string(ingest.RunFailed) || got.End.Class != string(ingest.EndTransient) || got.End.Reason == "" || got.End.Reason == "the assembly failed" {
		t.Errorf("the run that failed is read as %+v: %v", got, err)
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run WHERE run_no IN ($1, $2) AND ended_at IS NULL AND attempt = 1`, r2.No, r3.No); n != 1 {
		t.Error("the run another server took was touched, or the run that cleans was not taken")
	}
	e.src.mu.Lock()
	e.src.beginErr = nil
	e.src.mu.Unlock()
	gone := svcOpenRun(t, e, "src_g", "srv-a")
	noReader := svcOpenRun(t, e, "src_r2", "srv-a")
	e.src.svcAdd(svcPlan(t, e.reg, svcSmallSourceJSON("src_r2"), svcSmallMappingJSON("src_r2")), nil)
	e.src.mu.Lock()
	delete(e.src.readers, "src_r2")
	e.src.mu.Unlock()
	c, _ := e.svcService("srv-a", nil)
	if _, err := c.TakeOver(e.ctx); err != nil {
		t.Fatal(err)
	}
	for _, l := range []ingest.RunLease{gone, noReader} {
		d := e.svcAwait(l.No)
		if d.res.End.Stage != ingest.RunFailed || d.res.End.Class != ingest.EndConfig {
			t.Errorf("the run %d came out as %+v", l.No, d.res)
		}
	}
	if d, _ := c.Get(e.ctx, gone.No); d.End.Code != string(ingest.CodeDefinitionsChanged) {
		t.Errorf("a run whose source is not in the definitions any more ends with %q", d.End.Code)
	}
}
