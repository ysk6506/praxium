package ingestsvc_test

import (
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// svcChanges collects what the service tells of the runs.
type svcChanges struct {
	mu   sync.Mutex
	list []ingestsvc.RunChange
}

func (c *svcChanges) tell(r ingestsvc.RunChange) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, r)
}

func (c *svcChanges) of(no int64) []ingestsvc.RunChange {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []ingestsvc.RunChange
	for _, r := range c.list {
		if r.Run == no {
			out = append(out, r)
		}
	}
	return out
}

// [REQ-538] [REQ-144]
// A run that ends is told once to Config.Changed, with the KG and source it is of, how it ended, where its apply took the KG and what its
// difference changed by type (the facts the events of the server are made of), and a run that is canceled is told as canceled.
func TestSvcARunThatEndsIsToldWithWhatItChanged(t *testing.T) {
	e := svcOpen(t)
	rd := e.svcDefine()
	told := &svcChanges{}
	a, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Changed = told.tell })
	no, err := a.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	got := told.of(no)
	if len(got) != 1 {
		t.Fatalf("the run was told %d times: %+v", len(got), got)
	}
	r := got[0]
	if r.KG != e.kg.ID || r.Source != "src_inv" || r.End.Stage != ingest.RunSucceeded {
		t.Fatalf("what was told: %+v", r)
	}
	if r.Applied.ToSeq <= r.Applied.FromSeq {
		t.Errorf("the apply took the KG from %d to %d: it changed rows", r.Applied.FromSeq, r.Applied.ToSeq)
	}
	racks := 0
	for _, x := range r.Report.Diff.Tally {
		if x.Kind == ingest.DiffObject && x.Type == "Rack" && x.Change == ingest.DiffAdded {
			racks += x.Rows
		}
	}
	if racks != 3 {
		t.Errorf("the difference added %d racks, want 3: %+v", racks, r.Report.Diff.Tally)
	}

	rd.svcHold()
	again, err := a.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-rd.entered
	if err := a.Cancel(e.ctx, again); err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(again); d.res.End.Stage != ingest.RunCanceled {
		t.Fatalf("the second run came out as %+v: %v", d.res, d.err)
	}
	if got := told.of(again); len(got) != 1 || got[0].End.Stage != ingest.RunCanceled {
		t.Fatalf("the canceled run was told as %+v", got)
	}
}
