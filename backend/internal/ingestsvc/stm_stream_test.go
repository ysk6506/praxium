package ingestsvc_test

import (
	"context"
	"fmt"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The smallest stream on a real server (REQ-125, REQ-126, REQ-127, ADR-0189). Every helper and type starts with stm.

const stmSourceJSON = `{"id":"src_stm","adapter":"http","connection":{"base_url":"https://api.example.test/v1","auth":{"kind":"none"}},"datasets":[
 {"id":"ds_sv","request":{"path":"/servers"},"records_path":"items","natural_key":["asset_id"],
  "columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"}]},
 {"id":"ds_state","request":{"path":"/state"},"records_path":"items","natural_key":["asset_id"],
  "columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"form_factor"}]}]}`

const stmMappingJSON = `{"feeds":[
 {"id":"f_sv","dataset":"ds_sv","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_state","dataset":"ds_state","object_type":"PhysicalServer","creates_objects":false,"basis":"observed",
  "attributes":[{"attribute":"form_factor","column":"form_factor"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`

func stmRec(id, form string) map[string]any {
	r := map[string]any{"asset_id": id, "serial": "sn-" + id, "manufacturer": "Zorvane"}
	if form != "" {
		r["form_factor"] = form
	}
	return r
}

func stmEvent(dataset, eventID string, rec map[string]any) ingest.ChangeEvent {
	return ingest.ChangeEvent{ID: eventID, Dataset: dataset, Record: rec}
}

// stmBatch is the source read the way a batch reads it: every record of a dataset, given whole. It makes the rows by the same definition
// (ingest.RowBuilder); a dataset it has no records of is not given.
type stmBatch struct{ records map[string][]map[string]any }

func (b *stmBatch) ReadPages(ctx context.Context, _ string, ds ingest.Dataset, opts ingest.PageOptions) iter.Seq2[ingest.Page, error] {
	return func(yield func(ingest.Page, error) bool) {
		recs, ok := b.records[ds.ID]
		if !ok {
			yield(ingest.Page{}, kernel.Errorf(kernel.CodeNotFound, "not given"))
			return
		}
		rb, err := ingest.NewRowBuilder(ds)
		if err != nil {
			yield(ingest.Page{}, err)
			return
		}
		w := ingest.NewPageWriter(ds, opts)
		for i, r := range recs {
			if !w.Add(ctx, rb.Record(r, i+1, ""), nil, yield) {
				return
			}
		}
		w.Finish(yield, ingest.Completeness{Complete: true})
	}
}

func (b *stmBatch) Check(ctx context.Context, source string, ds ingest.Dataset) ingest.CheckResult {
	return ingest.CheckFirstPage(ctx, b, source, ds)
}

// stmDefine adds the source with the batch reader.
func (e *svcEnv) stmDefine(records map[string][]map[string]any) *stmBatch {
	e.t.Helper()
	reg := e.reg
	src, err := ingest.ParseAdapterSource(strings.NewReader(stmSourceJSON))
	if err != nil {
		e.t.Fatal(err)
	}
	m, err := ingest.ParseMapping(strings.NewReader(stmMappingJSON))
	if err != nil {
		e.t.Fatal(err)
	}
	plan, err := ingest.CompileScale(reg, src, m)
	if err != nil {
		e.t.Fatal(err)
	}
	b := &stmBatch{records: records}
	e.src.mu.Lock()
	e.src.plans = append(e.src.plans, plan)
	e.src.readers[plan.Source.ID] = b
	e.src.mu.Unlock()
	return b
}

// stmContent is what the KG holds of its servers, without the numbers the objects were given: the documents of the type, sorted.
func stmContent(e *svcEnv, kg graph.KGID) string {
	e.t.Helper()
	typeNo := rhsTypeNo(e.t, e.reg, "PhysicalServer")
	table := fmt.Sprintf("s_%d.t_%d", e.svcInt(`SELECT kg_no FROM kg_catalog WHERE kg_id = $1`, kg.String()), typeNo)
	rows, err := e.admin.QueryContext(e.ctx, `SELECT doc::text FROM `+table+` ORDER BY doc::text`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, d)
	}
	return strings.Join(out, "\n")
}

func stmFlush(t *testing.T, e *svcEnv, s *ingestsvc.Service) int64 {
	t.Helper()
	no, started, err := s.FlushStream(e.ctx, "svc", "src_stm")
	if err != nil || !started {
		t.Fatalf("the flush of the events: started %v, %v", started, err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run of the events: %+v %v", d.res, d.err)
	}
	return no
}

// [REQ-125]
// The same records give the same KG whether they are read as one batch or come as events in several runs, repeated and out of order: the
// definition is the one, and a run of events changes the objects of the records it has and no other.
func TestStmTheRecordsGiveTheSameKGAsABatchAndAsEventsInPieces(t *testing.T) {
	all := map[string][]map[string]any{
		"ds_sv":    {stmRec("SV1", ""), stmRec("SV2", ""), stmRec("SV3", ""), stmRec("SV4", "")},
		"ds_state": {stmRec("SV1", "rack"), stmRec("SV2", "rack"), stmRec("SV3", "blade")}}
	one := svcOpen(t)
	one.stmDefine(all)
	s1, _ := one.svcService("srv-a", func(c *ingestsvc.Config) { c.ScheduleKG = "svc" })
	no, err := s1.Start(one.ctx, "svc", "src_stm", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := one.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the batch: %+v %v", d.res, d.err)
	}
	want := stmContent(one, one.kg.ID)
	if strings.Count(want, "\n") != 3 || !strings.Contains(want, "blade") {
		t.Fatalf("the batch made four servers, one of them a blade: %s", want)
	}

	pieces := svcOpen(t)
	pieces.stmDefine(map[string][]map[string]any{}) // a source that gives nothing when it is read
	s2, _ := pieces.svcService("srv-a", func(c *ingestsvc.Config) { c.StreamBatch = 3 })
	push := func(events ...ingest.ChangeEvent) ingestsvc.StreamPushResult {
		res, err := s2.PushEvents(pieces.ctx, "svc", "src_stm", events)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	// SV2 is on a state of the past first, and repeats; a state arrives before the server it is of
	if r := push(stmEvent("ds_state", "e1", stmRec("SV2", "blade")), stmEvent("ds_sv", "e2", stmRec("SV1", "")), stmEvent("ds_sv", "e2", stmRec("SV1", ""))); r.Accepted != 2 || r.Duplicate != 1 {
		t.Fatalf("a repeat is applied once: %+v", r)
	}
	push(stmEvent("ds_state", "e3", stmRec("SV2", "rack")), stmEvent("ds_sv", "e4", stmRec("SV2", "")))
	if n := s2.Gathered("svc", "src_stm"); n != 4 {
		t.Fatalf("gathered: %d", n)
	}
	stmFlush(t, pieces, s2) // StreamBatch is three: the oldest three
	if n := s2.Gathered("svc", "src_stm"); n != 1 {
		t.Fatalf("a run takes at most StreamBatch events: %d left", n)
	}
	push(stmEvent("ds_sv", "e5", stmRec("SV3", "")), stmEvent("ds_state", "e6", stmRec("SV1", "rack")), stmEvent("ds_state", "e7", stmRec("SV3", "blade")),
		stmEvent("ds_sv", "e8", stmRec("SV4", "")), stmEvent("ds_sv", "e2", stmRec("SV1", "")))
	for s2.Gathered("svc", "src_stm") > 0 {
		stmFlush(t, pieces, s2)
	}
	if got := stmContent(pieces, pieces.kg.ID); got != want {
		t.Fatalf("the KG of the events is not the KG of the batch:\n%s\nwant\n%s", got, want)
	}
	for _, r := range []int64{1, 2, 3} {
		if kind := pieces.svcInt(`SELECT count(*) FROM sync_run WHERE run_no = $1 AND kind = 'stream' AND trigger_kind = 'stream'`, r); kind != 1 {
			t.Fatalf("the run %d is a run of events", r)
		}
	}
}

// [REQ-126]
// An object is built by the feeds attribute by attribute: the attributes that a batch gives and the ones events give do not take each other's
// place, whichever comes later, and a batch run that does not read the dataset of the events leaves what they gave.
func TestStmBatchAndEventsGiveTheirOwnAttributesAndDoNotOverwriteEachOther(t *testing.T) {
	e := svcOpen(t)
	b := e.stmDefine(map[string][]map[string]any{"ds_sv": {stmRec("SV1", ""), stmRec("SV2", "")}})
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.ScheduleKG = "svc" })
	run := func() {
		no, err := s.Start(e.ctx, "svc", "src_stm", nil)
		if err != nil {
			t.Fatal(err)
		}
		if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
			t.Fatalf("the batch: %+v %v", d.res, d.err)
		}
	}
	run()
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_state", "s1", stmRec("SV1", "rack")), stmEvent("ds_state", "s2", stmRec("SV2", "blade"))}); err != nil {
		t.Fatal(err)
	}
	stmFlush(t, e, s)
	after := stmContent(e, e.kg.ID)
	if strings.Count(after, `"rack"`) != 1 || strings.Count(after, `"blade"`) != 1 || !strings.Contains(after, "SV1") || !strings.Contains(after, "SV2") {
		t.Fatalf("the attributes of the batch and of the events are on the objects: %s", after)
	}
	// the batch runs again, as it does on a schedule: it does not read the state, and the state stays
	run()
	if got := stmContent(e, e.kg.ID); got != after {
		t.Fatalf("a batch run that does not read the dataset of the events changed what they gave:\n%s\nwas\n%s", got, after)
	}
	// a later event changes the state of one server, and the batch's values stay
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_state", "s3", stmRec("SV1", "blade"))}); err != nil {
		t.Fatal(err)
	}
	stmFlush(t, e, s)
	if got := stmContent(e, e.kg.ID); strings.Count(got, `"blade"`) != 2 || !strings.Contains(got, "SV1") || !strings.Contains(got, "SV2") {
		t.Fatalf("an event changed the state of one server and nothing else: %s", got)
	}
	// the batch reads the state too, and it is the later of the values that holds
	b.records["ds_state"] = []map[string]any{stmRec("SV1", "rack"), stmRec("SV2", "rack")}
	run()
	if got := stmContent(e, e.kg.ID); strings.Count(got, `"rack"`) != 2 {
		t.Fatalf("the state the batch read: %s", got)
	}
}

// [REQ-127]
// A run of events that a safeguard stops waits for a person, and the events go on being gathered while it waits: the apply of the source is
// held and the gathering is not. A confirmed run applies, and the events gathered meanwhile go in the next run. A discarded run applies nothing.
func TestStmASafeguardHoldsTheApplyOfTheSourceAndTheGatheringGoesOn(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.Guards = func(accept []string) ingest.Guard {
			policy, err := ingest.ServicePolicy(accept)
			if err != nil {
				t.Error(err)
			}
			return &ingest.Safeguard{Policy: policy, Live: e.store}
		}
	})
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "a1", stmRec("SV1", ""))}); err != nil {
		t.Fatal(err)
	}
	held, started, err := s.FlushStream(e.ctx, "svc", "src_stm")
	if err != nil || !started {
		t.Fatalf("the flush: %v %v", started, err)
	}
	svcEventually(t, "the run of events waits for a person", func() bool {
		run, err := s.Get(e.ctx, held)
		return err == nil && run.Stage == string(ingest.RunAwaitingConfirmation)
	})
	if run, _ := s.Get(e.ctx, held); run.Trigger != ingest.TriggerStream || len(run.Guard) == 0 || !run.Guard[0].Stop || e.svcHead(e.kg.ID).Rows != 0 {
		t.Fatalf("the held run: %+v", run)
	}
	// the gathering goes on: events are taken, and no run of the source starts while the held one is open
	if r, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "a2", stmRec("SV2", "")), stmEvent("ds_sv", "a3", stmRec("SV3", ""))}); err != nil || r.Accepted != 2 {
		t.Fatalf("a push while a run is held: %+v %v", r, err)
	}
	if _, started, err := s.FlushStream(e.ctx, "svc", "src_stm"); err != nil || started || s.Gathered("svc", "src_stm") != 2 {
		t.Fatalf("a flush while a run is held starts nothing and keeps the events: %v %v gathered %d", started, err, s.Gathered("svc", "src_stm"))
	}
	if err := s.Confirm(e.ctx, held); err != nil {
		t.Fatal(err)
	}
	for d := e.svcAwait(held); d.res.End.Stage != ingest.RunSucceeded; d = e.svcAwait(held) {
		if d.err != nil || d.res.Left != ingest.LeftAwaiting { // the first report is the pause, the next the end
			t.Fatalf("the confirmed run: %+v %v", d.res, d.err)
		}
	}
	if n := strings.Count(stmContent(e, e.kg.ID), `"v": "SV`); n != 1 {
		t.Fatalf("the confirmed run applied the first event only: %d", n)
	}
	// the next run takes what was gathered while the first waited; no safeguard stops it now that the source has applied
	stmFlush(t, e, s)
	if n := strings.Count(stmContent(e, e.kg.ID), `"v": "SV`); n != 3 {
		t.Fatalf("the events gathered meanwhile are applied by the next run: %d", n)
	}

	// a held run that is discarded applies nothing and leaves what was gathered after it
	e2 := svcOpen(t)
	e2.stmDefine(map[string][]map[string]any{})
	s2, _ := e2.svcService("srv-a", func(c *ingestsvc.Config) {
		c.Guards = func(accept []string) ingest.Guard {
			policy, _ := ingest.ServicePolicy(accept)
			return &ingest.Safeguard{Policy: policy, Live: e2.store}
		}
	})
	_, _ = s2.PushEvents(e2.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "b1", stmRec("SV1", ""))})
	h2, _, _ := s2.FlushStream(e2.ctx, "svc", "src_stm")
	svcEventually(t, "the second run of events waits", func() bool {
		run, err := s2.Get(e2.ctx, h2)
		return err == nil && run.Stage == string(ingest.RunAwaitingConfirmation)
	})
	_, _ = s2.PushEvents(e2.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "b2", stmRec("SV2", ""))})
	if err := s2.Discard(e2.ctx, h2); err != nil {
		t.Fatal(err)
	}
	if run, _ := s2.Get(e2.ctx, h2); run.Stage != string(ingest.RunDiscarded) || e2.svcHead(e2.kg.ID).Rows != 0 || s2.Gathered("svc", "src_stm") != 1 {
		t.Fatalf("a discarded run applies nothing and the later events stay: %+v gathered %d", run, s2.Gathered("svc", "src_stm"))
	}
}

// [REQ-125]
// What a push is refused for, and what the buffer does when it is full; the events of a run that was left in the middle of its receiving are lost.
func TestStmAPushIsCheckedAndTheBufferIsBounded(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	e.svcDefineSmall("filesrc")
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.StreamBuffer = 3 })
	bad := map[string][]ingest.ChangeEvent{
		"a dataset the source does not have": {stmEvent("ds_none", "x", stmRec("SV1", ""))},
		"no id":                              {stmEvent("ds_sv", "", stmRec("SV1", ""))},
		"no record":                          {stmEvent("ds_sv", "x", nil)},
	}
	for name, events := range bad {
		if _, err := s.PushEvents(e.ctx, "svc", "src_stm", events); kernel.CodeOf(err) != kernel.CodeInvalidValue {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.PushEvents(e.ctx, "svc", "src_none", []ingest.ChangeEvent{stmEvent("ds_sv", "x", stmRec("SV1", ""))}); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Errorf("a source that is not there: %v", err)
	}
	if _, err := s.PushEvents(e.ctx, "svc", "filesrc", []ingest.ChangeEvent{stmEvent("ds_filesrc", "x", stmRec("SV1", ""))}); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a dataset of a file is read as a file: %v", err)
	}
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "1", stmRec("SV1", "")), stmEvent("ds_sv", "2", stmRec("SV2", "")), stmEvent("ds_sv", "3", stmRec("SV3", ""))}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "4", stmRec("SV4", ""))}); kernel.CodeOf(err) != ingestsvc.CodeStreamFull || s.Gathered("svc", "src_stm") != 3 {
		t.Fatalf("a full buffer takes nothing of the push: %v gathered %d", err, s.Gathered("svc", "src_stm"))
	}
	if r, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "1", stmRec("SV1", ""))}); err != nil || r.Duplicate != 1 {
		t.Fatalf("a repeat takes no room: %+v %v", r, err)
	}
	if _, started, err := s.FlushStream(e.ctx, "svc", "no_events_here"); err != nil || started {
		t.Fatalf("a flush of a source with no events: %v %v", started, err)
	}
}

// [REQ-125]
// A run of events that its server left in the middle of its receiving cannot be taken over: its events were in that server's memory. It ends
// as canceled with its own code, and the source can be run again.
func TestStmARunOfEventsLeftReceivingEndsWhenAnotherServerTakesItOver(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	s, _ := e.svcService("srv-b", nil)
	if _, err := e.store.PutSource(e.ctx, e.kg.ID, "src_stm", []string{"ds_sv", "ds_state"}); err != nil {
		t.Fatal(err)
	}
	l, err := e.store.OpenRun(e.ctx, ingest.RunOpen{KG: e.kg.ID, Source: "src_stm", Kind: ingest.RunKindStream, Trigger: ingest.TriggerStream, Owner: "srv-a", Term: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	e.svcExec(`UPDATE sync_run SET lease_until = now() - interval '1 second' WHERE run_no = $1`, l.No)
	taken, err := s.TakeOver(e.ctx)
	if err != nil || len(taken) != 0 {
		t.Fatalf("a run of events is not driven again: %v %v", taken, err)
	}
	run, err := s.Get(e.ctx, l.No)
	if err != nil || run.Stage != string(ingest.RunCanceled) || run.End.Code != string(ingestsvc.CodeStreamLost) {
		t.Fatalf("the run: %+v %v", run, err)
	}
}
