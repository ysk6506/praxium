package ingestsvc_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The test of the set a run that is taken over reads by (ADR-0162). The sets are made up. The one type it adds starts with rld and declares
// the one method of the record of runs that no other test file of this folder declares or calls.

// rldKeepFails is the record of runs whose keeping of the set of a run fails.
type rldKeepFails struct{ ingestsvc.Store }

func (rldKeepFails) KeepRunSet(context.Context, ingest.RunLease, int64, kernel.Hash) error {
	return errors.New("the record of runs cannot be written")
}

// [REQ-795]
// A run that a server takes over reads by the set that server holds (ADR-0156), and the record of runs says so from the take-over (ADR-0162):
// the move of the definitions of its KG to that set, which its lease asks for, then sees a run of the same set and not one of the set the
// run was opened with, so the run applies with the set and its version carries it. A take-over that cannot keep the set does not drive the
// run, and the next take-over does.
func TestRldARunTakenOverKeepsTheSetOfTheServerThatTookIt(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("src_t")
	left := svcOpenRun(t, e, "src_t", "srv-a")
	one, two := rhsSet(t, 1), rhsSet(t, 2)
	e.svcExec(`INSERT INTO sync_run_definitions (run_no, definition_set_no, definition_set_hash) VALUES ($1, 1, $2)`, left.No, one.Hash[:])
	sources := rhsSources(e, two)
	sources.bring = func(ctx context.Context, kg graph.KGID) error { return rhsMove(ctx, e.kgs, kg, two, e.reg) }
	failing, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Sources, c.Store = sources, rldKeepFails{e.store} })
	if taken, err := failing.TakeOver(e.ctx); err == nil || len(taken) != 0 || !strings.Contains(err.Error(), "cannot be written") {
		t.Fatalf("a take-over that cannot keep the set of the run: %v %v", taken, err)
	}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Sources = sources })
	taken, err := s.TakeOver(e.ctx)
	if err != nil || !slices.Equal(taken, []int64{left.No}) {
		t.Fatalf("the server took over %v: %v", taken, err)
	}
	if d := e.svcAwait(left.No); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run taken over came out as %+v: %v", d.res, d.err)
	}
	if n := e.svcInt(`SELECT definition_set_no FROM sync_run_definitions WHERE run_no = $1`, left.No); n != two.No {
		t.Errorf("the run taken over keeps D-%d, not the set of the server that took it", n)
	}
	if rhsLastVersion(t, e.kgs, e.kg.ID) != two.Hash || sources.brought != 1 {
		t.Errorf("the version of the run carries %s, brought %d", rhsLastVersion(t, e.kgs, e.kg.ID), sources.brought)
	}
}
