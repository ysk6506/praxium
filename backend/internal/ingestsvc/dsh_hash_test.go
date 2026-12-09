package ingestsvc_test

import (
	"context"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// dshSpy is the store of the KGs of a service that notes the requests for a lease. Every helper and type of this file starts with dsh.
type dshSpy struct {
	ingestsvc.KGs
	mu   sync.Mutex
	reqs []graph.LeaseRequest
}

func (s *dshSpy) AcquireLease(ctx context.Context, req graph.LeaseRequest) (graph.Lease, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, req)
	s.mu.Unlock()
	return s.KGs.AcquireLease(ctx, req)
}

// [REQ-788] [REQ-789]
// A run takes the effective hash of the definition set the server holds and every request of the service for the lease of the KG carries
// it, so the store grants the lease only while the KG writes with that set, and the version the run seals carries the set.
func TestDshTheServiceAsksTheLeaseWithTheEffectiveHashOfTheSetAndTheVersionCarriesIt(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("src_h")
	set := rhsSet(t, 4)
	if err := rhsMove(e.ctx, e.kgs, e.kg.ID, set, e.reg); err != nil {
		t.Fatal(err)
	}
	sources := rhsSources(e, set)
	spy := &dshSpy{KGs: e.kgs}
	s, _ := e.svcService("srv-h", func(c *ingestsvc.Config) { c.Sources = sources; c.KGs = spy })
	no, err := s.Start(e.ctx, "svc", "src_h", nil)
	if err != nil {
		t.Fatalf("a start: %v", err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	spy.mu.Lock()
	defer spy.mu.Unlock()
	asked := 0
	for _, req := range spy.reqs {
		if req.KG != e.kg.ID {
			continue
		}
		asked++
		if req.DefinitionSetHash != set.Hash {
			t.Errorf("a lease was asked with the hash %s, not the one of the set %s", req.DefinitionSetHash, set.Hash)
		}
	}
	if asked == 0 {
		t.Error("the service asked for no lease")
	}
	if got := rhsLastVersion(t, e.kgs, e.kg.ID); got != set.Hash {
		t.Errorf("the version of the run carries %s, not the set %s", got, set.Hash)
	}
}
