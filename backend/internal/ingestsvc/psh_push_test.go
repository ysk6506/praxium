package ingestsvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// The tests of the runs that an envelope makes (REQ-123, REQ-224). The names of the tests and of their helpers start with psh.

// pshSource is the small source of the id with its push opened or shut.
func pshSource(id string, push bool) (string, string) {
	src, m := svcSmallSource(id)
	if push {
		src = strings.Replace(src, `"adapter":"file",`, `"adapter":"file","push":{"enabled":true},`, 1)
	}
	return src, m
}

// pshEnvelope is an envelope of the dataset of the small source of id, with the capture given and two servers (one more when more).
func pshEnvelope(id, capture string, more bool) ingest.Envelope {
	recs := fmt.Sprintf(`{"kind":"added","seq":1,"body":{"asset_id":"%[1]s-1","serial":"sn1","manufacturer":"Maker-%[1]s"}},
	 {"kind":"modified","seq":2,"body":{"asset_id":"%[1]s-2","serial":"sn2","manufacturer":"Maker-%[1]s"}}`, id)
	if more {
		recs += fmt.Sprintf(`,{"kind":"added","seq":3,"body":{"asset_id":"%[1]s-3","serial":"sn3","manufacturer":"Maker-%[1]s"}}`, id)
	}
	doc := fmt.Sprintf(`{"envelope_version":"1","source_id":"src_%[1]s","dataset_id":"ds_src_%[1]s","capture_id":%[2]q,"mode":"full","capture_complete":true,"records":[%[3]s]}`, id, capture, recs)
	env, err := ingest.ParseEnvelope(strings.NewReader(doc), 0)
	if err != nil {
		panic(err)
	}
	return env
}

func pshDefine(e *svcEnv, id string, push bool) *svcReader {
	e.t.Helper()
	src, m := pshSource("src_"+id, push)
	return e.src.svcAdd(svcPlan(e.t, e.reg, src, m), svcSmallRows("src_"+id))
}

// [REQ-123] [REQ-224]
// An envelope runs through the runner like any run: the records of its dataset are the rows, the run is of the trigger push and the source
// itself is never read. The same event sent again is received once and says the run it made; an event of another id is another run that
// finds nothing to change. A source that has not opened the push, and a dataset the source does not have, are refused before a run is opened.
func TestPshAnEnvelopeRunsThroughTheRunnerAndTheSameEventIsReceivedOnce(t *testing.T) {
	e := svcOpen(t)
	closed := pshDefine(e, "shut", false)
	rd := pshDefine(e, "open", true)
	s, _ := e.svcService("srv-a", nil)

	if _, err := s.Push(e.ctx, "svc", pshEnvelope("shut", "cap_1", false), "", false); !svcCodeIs(err, ingestsvc.CodePushClosed) {
		t.Fatalf("a source that has not opened the push: %v", err)
	}
	bad := pshEnvelope("open", "cap_1", false)
	bad.DatasetID = "ds_nothing"
	if _, err := s.Push(e.ctx, "svc", bad, "", false); !svcCodeIs(err, ingestsvc.CodePushDataset) {
		t.Fatalf("a dataset the source does not have: %v", err)
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run`); n != 0 {
		t.Fatalf("%d runs were opened by what was refused", n)
	}

	first, err := s.Push(e.ctx, "svc", pshEnvelope("open", "cap_1", false), "", false)
	if err != nil || first.Duplicate || first.Run == 0 || first.Records != 2 {
		t.Fatalf("the first push: %+v %v", first, err)
	}
	if d := e.svcAwait(first.Run); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	run, err := s.Get(e.ctx, first.Run)
	if err != nil || run.Trigger != ingest.TriggerPush || run.Source != "src_open" || run.Report.Identify.NewObjects != 2 {
		t.Fatalf("the run as read: %+v %v", run, err)
	}
	head := e.svcHead(e.kg.ID)
	if head.Rows == 0 {
		t.Fatal("the envelope left the KG empty")
	}
	if rd.svcReads() != 0 || closed.svcReads() != 0 {
		t.Errorf("the source was read %d times: an envelope reads nothing from it", rd.svcReads())
	}

	again, err := s.Push(e.ctx, "svc", pshEnvelope("open", "cap_1", true), "", false)
	if err != nil || !again.Duplicate || again.Run != first.Run {
		t.Fatalf("the same event again: %+v %v", again, err)
	}
	viaHeader, err := s.Push(e.ctx, "svc", pshEnvelope("open", "cap_other", false), "cap_1", false)
	if err != nil || !viaHeader.Duplicate || viaHeader.Run != first.Run {
		t.Fatalf("the same event id given by the caller: %+v %v", viaHeader, err)
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run`); n != 1 {
		t.Fatalf("%d runs after the same event three times, wanted 1", n)
	}

	next, err := s.Push(e.ctx, "svc", pshEnvelope("open", "cap_2", false), "", false)
	if err != nil || next.Duplicate || next.Run == first.Run {
		t.Fatalf("another event: %+v %v", next, err)
	}
	if d := e.svcAwait(next.Run); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the second run came out as %+v: %v", d.res, d.err)
	}
	if got := e.svcHead(e.kg.ID); got.Sum != head.Sum || got.Rows != head.Rows {
		t.Errorf("the same records again changed the KG: %x/%d then %x/%d", head.Sum, head.Rows, got.Sum, got.Rows)
	}

	// a webhook of the kind records is the definition that opens the push, so the source needs no push.enabled for it
	hooked, err := s.Push(e.ctx, "svc", pshEnvelope("shut", "cap_h", false), "evt-1", true)
	if err != nil || hooked.Run == 0 {
		t.Fatalf("an envelope that came by a webhook: %+v %v", hooked, err)
	}
	if d := e.svcAwait(hooked.Run); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run of the webhook came out as %+v: %v", d.res, d.err)
	}
}

// [REQ-224]
// An envelope goes through the safeguards as any run does, and nobody watches it, so a run they stop waits for a person: the same event sent
// again meanwhile is the run that waits, the person confirms it and its rows are applied, and an event whose run was discarded is let in
// again, since an event that came to nothing is not one that was received.
func TestPshAnEnvelopeThatTheSafeguardsStopWaitsForAPersonAndAnEventThatCameToNothingIsLetInAgain(t *testing.T) {
	e := svcOpen(t)
	pshDefine(e, "open", true)
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.Guards = func(accept []string) ingest.Guard {
			policy, err := ingest.ServicePolicy(accept)
			if err != nil {
				t.Error(err)
			}
			return &ingest.Safeguard{Policy: policy, Live: e.store}
		}
	})
	first, err := s.Push(e.ctx, "svc", pshEnvelope("open", "cap_1", false), "", false)
	if err != nil {
		t.Fatal(err)
	}
	waiting := func(no int64) func() bool {
		return func() bool {
			r, err := s.Get(e.ctx, no)
			return err == nil && r.Stage == string(ingest.RunAwaitingConfirmation)
		}
	}
	svcEventually(t, "the run of the envelope waits for its review", waiting(first.Run))
	if e.svcHead(e.kg.ID).Rows != 0 {
		t.Fatal("the run was applied before its review")
	}
	if dup, err := s.Push(e.ctx, "svc", pshEnvelope("open", "cap_1", false), "", false); err != nil || !dup.Duplicate || dup.Run != first.Run {
		t.Fatalf("the same event while its run waits: %+v %v", dup, err)
	}
	if err := s.Confirm(e.ctx, first.Run); err != nil {
		t.Fatal(err)
	}
	svcEventually(t, "the confirmed run succeeds", func() bool {
		r, err := s.Get(e.ctx, first.Run)
		return err == nil && r.Stage == string(ingest.RunSucceeded)
	})
	if e.svcHead(e.kg.ID).Rows == 0 {
		t.Error("the confirmed run applied nothing: its rows were lost")
	}

	// a second source, whose first run waits and is discarded
	pshDefine(e, "other", true)
	one, err := s.Push(e.ctx, "svc", pshEnvelope("other", "cap_9", false), "", false)
	if err != nil {
		t.Fatal(err)
	}
	svcEventually(t, "the run of the other source waits for its review", waiting(one.Run))
	if err := s.Discard(e.ctx, one.Run); err != nil {
		t.Fatal(err)
	}
	again, err := s.Push(e.ctx, "svc", pshEnvelope("other", "cap_9", false), "", false)
	if err != nil || again.Duplicate || again.Run == one.Run {
		t.Fatalf("the event whose run was discarded: %+v %v", again, err)
	}
}

// [REQ-224]
// A run of an envelope that a server takes over after its rows are gone (the server that held them went down) ends as a failure that may
// pass, so that the sender sends the envelope again.
func TestPshARunOfAnEnvelopeTakenOverWithoutItsRowsEndsAsAFailureThatMayPass(t *testing.T) {
	e := svcOpen(t)
	pshDefine(e, "open", true)
	if _, err := e.store.AttachSource(e.ctx, e.kg.ID, "src_open", []string{"ds_src_open"}); err != nil {
		t.Fatal(err)
	}
	// a run of the trigger push that a server that is gone opened, and that no server of this process holds the rows of
	lease, err := e.store.OpenRun(e.ctx, ingest.RunOpen{KG: e.kg.ID, Source: "src_open", Trigger: ingest.TriggerPush, Owner: "srv-gone", Term: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	s, _ := e.svcService("srv-b", nil)
	if _, err := s.TakeOver(e.ctx); err != nil {
		t.Fatal(err)
	}
	rec, err := s.Get(e.ctx, lease.No)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Stage != string(ingest.RunFailed) || rec.End.Class != string(ingest.EndTransient) {
		t.Fatalf("the run taken over without its rows is %s (%s)", rec.Stage, rec.End.Class)
	}
	// it does not fail quietly: the state of the run says that the rows are gone and what to do, which the sender reads (ADR-0212)
	if rec.End.Code != string(ingestsvc.CodeRowsLost) || !strings.Contains(rec.End.Reason, "send them again") {
		t.Fatalf("the run says %q / %q", rec.End.Code, rec.End.Reason)
	}
}

// spyInputs is a record of runs that tells what was kept for a run, and can refuse to keep it.
type spyInputs struct {
	ingestsvc.Store
	inputs  ingestsvc.RunInputs
	refuse  bool
	mu      sync.Mutex
	saved   map[int64][]byte
	dropped []int64
}

func (s *spyInputs) SaveRunInput(ctx context.Context, no int64, kind string, payload []byte) error {
	if s.refuse {
		return errors.New("the database cannot be written")
	}
	if err := s.inputs.SaveRunInput(ctx, no, kind, payload); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saved == nil {
		s.saved = map[int64][]byte{}
	}
	s.saved[no] = payload
	return nil
}
func (s *spyInputs) ReadRunInput(ctx context.Context, no int64) (string, []byte, error) {
	return s.inputs.ReadRunInput(ctx, no)
}
func (s *spyInputs) DropRunInput(ctx context.Context, no int64) error {
	s.mu.Lock()
	s.dropped = append(s.dropped, no)
	s.mu.Unlock()
	return s.inputs.DropRunInput(ctx, no)
}

// [REQ-1191]
// The rows of an envelope are written to the record of runs before the push is answered, and go when the run is over: a push whose rows cannot be written
// is not accepted (an error, no run left open), and the same event sent again is let through.
func TestPshTheRowsOfAnEnvelopeAreWrittenBeforeThePushIsAnsweredAndGoWithTheRun(t *testing.T) {
	e := svcOpen(t)
	pshDefine(e, "open", true)
	spy := &spyInputs{Store: e.store, inputs: e.store}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Store = spy })

	spy.refuse = true
	_, err := s.Push(e.ctx, "svc", pshEnvelope("open", "cap_1", false), "", false)
	if !svcCodeIs(err, ingestsvc.CodeRowsNotKept) {
		t.Fatalf("a push whose rows cannot be written: %v", err)
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run WHERE stage = 'failed' AND end_code = 'ingest_rows_not_kept'`); n != 1 {
		t.Fatalf("%d runs ended as not kept", n)
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run WHERE stage NOT IN ('succeeded', 'failed', 'canceled', 'discarded')`); n != 0 {
		t.Fatalf("%d runs stay open, which would refuse the next push", n)
	}

	spy.refuse = false
	env := pshEnvelope("open", "cap_1", false)
	res, err := s.Push(e.ctx, "svc", env, "", false)
	if err != nil || res.Duplicate {
		t.Fatalf("the same event after the refusal: %+v %v", res, err)
	}
	spy.mu.Lock()
	saved := spy.saved[res.Run]
	spy.mu.Unlock()
	var kept ingest.Envelope
	if err := json.Unmarshal(saved, &kept); err != nil || len(kept.Records) != len(env.Records) || kept.CaptureID != "cap_1" {
		t.Fatalf("the rows kept for the run answered: %v %+v", err, kept)
	}
	if d := e.svcAwait(res.Run); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	svcEventually(t, "the rows of a run that is over are deleted", func() bool {
		return e.svcInt(`SELECT count(*) FROM sync_run_input`) == 0
	})
}

// [REQ-1191]
// A run of an envelope whose server went down after the push was answered is taken over by the next server with the rows it kept, and succeeds:
// the rows are not lost with the memory of the server that took them.
func TestPshARunOfAnEnvelopeTakenOverAfterARestartUsesTheRowsItKept(t *testing.T) {
	e := svcOpen(t)
	pshDefine(e, "open", true)
	if _, err := e.store.AttachSource(e.ctx, e.kg.ID, "src_open", []string{"ds_src_open"}); err != nil {
		t.Fatal(err)
	}
	// what the server that is gone did: opened the run and kept the rows before it answered
	nos, err := e.store.SourcesOf(e.ctx, e.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	plans := map[int64]*ingest.Plan{}
	e.src.mu.Lock()
	for _, p := range e.src.plans {
		if no, ok := nos[p.Source.ID]; ok {
			plans[no] = p
		}
	}
	e.src.mu.Unlock()
	bundle, err := ingest.NewPlanBundle(plans)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := e.store.OpenRunAsked(e.ctx, ingest.RunOpen{KG: e.kg.ID, Source: "src_open", Trigger: ingest.TriggerPush, Owner: "srv-gone", Term: time.Millisecond,
		DefinitionSet: bundle.DefinitionSet()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(pshEnvelope("open", "cap_1", true))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.SaveRunInput(e.ctx, lease.No, "envelope", payload); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)

	s, _ := e.svcService("srv-b", nil)
	if _, err := s.TakeOver(e.ctx); err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(lease.No); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run taken over came out as %+v: %v", d.res, d.err)
	}
	run, err := s.Get(e.ctx, lease.No)
	if err != nil || run.Report.Identify.NewObjects != 3 {
		t.Fatalf("the run applied %+v (%v), wanted the three records of the envelope", run.Report.Identify, err)
	}
	if e.svcHead(e.kg.ID).Rows == 0 {
		t.Error("the rows that survived the restart left the KG empty")
	}
}
