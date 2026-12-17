package ingestsvc_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-1802] [REQ-1800]
// A run of events is made of the runs of its chunks (ADR-0228), and the lines that could not be read of all of them are named in the report of the run it
// closes into, the earlier chunk's first and the later one's after them, at most ten (ADR-0250): the report of a stream run is as good a witness as the
// report of any other run.
func TestWroTheLinesOfAStreamRunThatCouldNotBeReadAreNamedFromAllItsChunks(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	clock := kernel.NewManualClock(svcT0)
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.StreamBatch = 100; c.Clock = clock })
	// an event whose record has no natural key (asset_id) cannot become a row
	bad := func(prefix string, n int) []ingest.ChangeEvent {
		var out []ingest.ChangeEvent
		for i := 0; i < n; i++ {
			out = append(out, stmEvent("ds_sv", fmt.Sprintf("%s-%d", prefix, i), map[string]any{"serial": fmt.Sprintf("sn-%s-%d", prefix, i), "manufacturer": "Zorvane"}))
		}
		return out
	}
	push := func(events ...ingest.ChangeEvent) {
		t.Helper()
		if _, err := s.PushEvents(e.ctx, "svc", "src_stm", events); err != nil {
			t.Fatal(err)
		}
	}
	push(append([]ingest.ChangeEvent{stmEvent("ds_sv", "g1", stmRec("SV1", ""))}, bad("a", 7)...)...)
	stmFlush(t, e, s)
	push(append(bad("b", 7), stmEvent("ds_sv", "g2", stmRec("SV2", "")))...)
	stmFlush(t, e, s)
	clock.Advance(11 * time.Minute)
	if _, err := s.FlushDueStreams(e.ctx); err != nil {
		t.Fatal(err)
	}
	page, err := s.List(e.ctx, ingestsvc.Filter{Source: "src_stm", Stages: []string{string(ingest.RunSucceeded)}})
	if err != nil || len(page.Runs) != 1 || page.Runs[0].Kind != ingest.RunKindStream {
		t.Fatalf("the run the stream closed into: %+v %v", page.Runs, err)
	}
	var ds ingest.ReportDataset
	for _, d := range page.Runs[0].Report.Datasets {
		if d.Dataset == "ds_sv" {
			ds = d
		}
	}
	if ds.Unreadable != 14 || ds.Samples == nil || ds.Samples.Count != ingest.MaxLineSamples || len(ds.Samples.Items) != ingest.MaxLineSamples {
		t.Fatalf("14 lines could not be read and ten are named: %+v", ds)
	}
	for i, it := range ds.Samples.Items {
		if it.Kind != "unreadable_line" || it.Code == "" || it.Text == "" {
			t.Errorf("the sample %d: %+v", i, it)
		}
	}
	// the outcome the REST answer and the screens give is made of this report, once
	if out := page.Runs[0].Outcome(); out.End == nil || len(out.Datasets) != 1 || out.Datasets[0].Dataset != "ds_sv" || out.Datasets[0].Unreadable != 14 {
		t.Errorf("the outcome of the run: %+v", out)
	}
}

// [REQ-1807]
// A run that ends because its rows could not be written says why: the cause is kept with the end, as every failed end keeps one (ADR-0250), and the words
// it keeps are the ones the database gave, cleaned.
func TestWroARunWhoseRowsWereNotKeptHasTheCauseOfItsEnd(t *testing.T) {
	e := svcOpen(t)
	pshDefine(e, "open", true)
	spy := &spyInputs{Store: e.store, inputs: e.store, refuse: true}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Store = spy })
	if _, err := s.Push(e.ctx, "svc", pshEnvelope("open", "cap_1", false), "", false); !svcCodeIs(err, ingestsvc.CodeRowsNotKept) {
		t.Fatalf("a push whose rows cannot be written: %v", err)
	}
	var cause string
	if err := e.admin.QueryRowContext(e.ctx, `SELECT counts->>'end_cause' FROM sync_run WHERE end_code = 'ingest_rows_not_kept'`).Scan(&cause); err != nil {
		t.Fatal(err)
	}
	if cause != "the database cannot be written" {
		t.Errorf("the cause of the end is %q", cause)
	}
}
