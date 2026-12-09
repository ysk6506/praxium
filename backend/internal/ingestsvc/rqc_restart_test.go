package ingestsvc_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The state of the ingestion is in the tables of the database and not in the server: a server that is started again (a new service on
// the same database, as a process that comes back) finds the run and its report as they were, the state of the source and of its
// datasets, and the KG; and a run of the same rows that it makes changes nothing, which only a state that was kept can do. The helpers
// of this file start with rqc.

// [REQ-552]
func TestRqcAServerThatStartsAgainFindsTheRunTheStateAndTheKGAsTheyWereAndTheNextRunChangesNothing(t *testing.T) {
	e := svcOpen(t)
	e.svcDefine()
	a, stopA := e.svcService("srv-a", nil)
	no, err := a.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the first run came out as %+v: %v", d.res, d.err)
	}
	wantHead, wantReport := svcOutcome(t, e, a, no)
	state := func() [3]int64 {
		return [3]int64{e.svcInt(`SELECT count(*) FROM source_state`), e.svcInt(`SELECT count(*) FROM source_dataset`), e.svcInt(`SELECT count(*) FROM sync_run`)}
	}
	hashBefore := e.svcHead(e.kg.ID)
	before := state()
	if before[0] != 1 || before[1] != 3 || before[2] != 1 {
		t.Fatalf("the state after the run: %v", before)
	}

	stopA()
	b, _ := e.svcService("srv-a", nil)
	if taken, err := b.TakeOver(e.ctx); err != nil || len(taken) != 0 {
		t.Fatalf("a server that comes back takes over %v: %v", taken, err)
	}
	if head, report := svcOutcome(t, e, b, no); head != wantHead || report != wantReport {
		t.Errorf("after the restart the run is\n%s\n%s\nand was\n%s\n%s", head, report, wantHead, wantReport)
	}
	if after := state(); after != before {
		t.Errorf("the state is %v after the restart, and was %v", after, before)
	}

	again, err := b.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(again); d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run after the restart came out as %+v: %v", d.res, d.err)
	}
	run, err := b.Get(e.ctx, again)
	if err != nil {
		t.Fatal(err)
	}
	if run.Report.Diff.Rows != 0 || run.Report.Diff.RetiredObjects != 0 {
		t.Errorf("the run after the restart changes the KG: %+v", run.Report.Diff)
	}
	for _, d := range run.Report.Datasets {
		if d.Unchanged != d.Records || d.Records == 0 {
			t.Errorf("the dataset %s: %+v, every record should be the one the state has", d.Dataset, d)
		}
	}
	if !e.svcHead(e.kg.ID).Equal(hashBefore) {
		t.Error("the KG is not the same after the run that followed the restart")
	}
}
