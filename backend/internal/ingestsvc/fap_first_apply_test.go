package ingestsvc_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// The first run of a source that a set of a high grade reaches waits for its review (REQ-220, REQ-418, ADR-0195). Every helper starts with fap.

type fapRecord struct {
	mu        sync.Mutex
	pending   map[string]string // source -> grade
	confirmed []string
}

func (f *fapRecord) FirstApplyPending(_ context.Context, source string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.pending[source]
	return g, ok, nil
}

func (f *fapRecord) ConfirmFirstApply(_ context.Context, source, _ string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.pending, source)
	f.confirmed = append(f.confirmed, source)
	return nil
}

// [REQ-220] [REQ-418] [REQ-221]
// A run that is started to apply by itself waits in awaiting_confirmation when a set of a high grade reaches its source; a source that no set reaches is
// applied as it was. A person's confirm applies the run and ends the wait, and the next run of the source applies by itself again; a discard leaves the wait.
func TestFapTheFirstRunOfAReachedSourceWaitsForAPerson(t *testing.T) {
	e := svcOpen(t)
	e.svcDefine()
	e.svcDefineSmall("other")
	rec := &fapRecord{pending: map[string]string{"src_inv": "R3"}}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.FirstApply = rec })
	other, err := s.Start(e.ctx, "svc", "other", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(other); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("a source that no set reaches is applied by itself: %+v %v", d.res, d.err)
	}
	rowsOther := e.svcHead(e.kg.ID).Rows
	no, err := s.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.Left != ingest.LeftAwaiting {
		t.Fatalf("the reached source waits though it was started to apply by itself: %+v %v", d.res, d.err)
	}
	run, err := s.Get(e.ctx, no)
	if err != nil || run.Stage != string(ingest.RunAwaitingConfirmation) || run.ApplyMode != ingest.ApplyAfterConfirmation {
		t.Fatalf("the run that waits: %+v %v", run, err)
	}
	if rows := e.svcHead(e.kg.ID).Rows; rows != rowsOther {
		t.Fatalf("the held run wrote %d rows beyond the %d of the other source before a person confirmed it", rows, rowsOther)
	}
	if err := s.Discard(e.ctx, no); err != nil {
		t.Fatal(err)
	}
	again, err := s.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(again); d.err != nil || d.res.Left != ingest.LeftAwaiting {
		t.Fatalf("a discard leaves the wait: the next run waits too: %+v %v", d.res, d.err)
	}
	if err := s.Confirm(e.ctx, again); err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(again); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the confirmed run is applied: %+v %v", d.res, d.err)
	}
	if len(rec.confirmed) != 1 || rec.confirmed[0] != "src_inv" {
		t.Fatalf("the wait of the source is over: %v", rec.confirmed)
	}
	last, err := s.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(last); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("after the confirm the source applies by itself again: %+v %v", d.res, d.err)
	}
}
