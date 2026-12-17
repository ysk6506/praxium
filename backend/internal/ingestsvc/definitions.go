package ingestsvc

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// A run and the definitions its KG writes with (ADR-0156, ADR-0142 decisions 11 and 17). A run takes one definition set D-n when it
// starts and reads by it to its end. Its KG writes with one set at a time, which moves under the lease of the KG only; the run asks the
// lease with the effective hash of its set, so it applies only while the KG writes with that set. The service brings the KG to the set of
// the run before the run is opened, unless another run of the KG that is not over reads by another set (that one goes to its end first),
// and once more when the lease is refused for the definitions. Then the run holds the gate of its KG (a run asks the lease of its KG only
// while it is at work), and the record of runs gives the gate to the runs of older sets first (pgingest's AdvanceRun): no other run of
// the KG applies before it, so nothing is left to wait for.

// bringAtOpen brings the KG to the set of a run that is about to be opened. A KG that cannot be brought yet (another holds its lease, or
// another run of it that is not over reads by another set) is left as it is: the lease of the run brings it later. A KG that writes with a set ahead of the
// run's, or that cannot be brought, refuses the start before a run is opened.
func (s *Service) bringAtOpen(ctx context.Context, kg graph.KGID, held HeldSources, setup Setup, set Definitions) error {
	if held == nil {
		return nil
	}
	other, err := RunWithOtherSet(ctx, s.cfg.Store, kg, set.Hash, 0)
	if err != nil || other != 0 {
		return err // a run of another set goes to its end first: the lease of this run brings the KG once it is at work
	}
	err = held.Bring(ctx, setup, kg)
	if kernel.CodeOf(err) == graph.CodeLeaseHeld {
		return nil
	}
	return err
}

// RunLister lists runs as the record of runs does (Store has it).
type RunLister interface {
	ListRuns(ctx context.Context, f ingest.RunFilter) ([]ingest.RunRecord, error)
}

// RunWithOtherSet is a run of the KG that is not over, other than except, whose definition set is not the one of the effective hash given
// (a run that keeps no set counts as another), or 0 when there is none. The definitions the KG writes with do not move while such a run
// goes on, since it applies with its own set (ADR-0156): the service asks it before it brings a KG, and a server's following before it
// moves one. Every run that is not over is read, a page at a time.
func RunWithOtherSet(ctx context.Context, record RunLister, kg graph.KGID, set kernel.Hash, except RunID) (RunID, error) {
	f := ingest.RunFilter{KG: kg, Stages: openStages(), Limit: ingest.MaxRunListLimit}
	for {
		runs, err := record.ListRuns(ctx, f)
		if err != nil {
			return 0, err
		}
		for _, r := range runs {
			if r.No != except && r.SetHash != set {
				return r.No, nil
			}
		}
		if len(runs) < f.PageLimit() {
			return 0, nil
		}
		f.Before = runs[len(runs)-1].No
	}
}

// RunBeforeMoveTo is a run of the KG that keeps the KG from moving to the definition set given (ADR-0156, ADR-0260), other than except, or 0 when there is none: a run that is
// in flight (not over, and not waiting for a person: it takes the newest set when it is confirmed) and keeps no set or another one of a number that is not above the set's. A
// run of a set above it does not keep the KG: it brings the KG on itself, when it comes to the gate after the runs of the sets before it.
func RunBeforeMoveTo(ctx context.Context, record RunLister, kg graph.KGID, set Definitions, except RunID) (RunID, error) {
	f := ingest.RunFilter{KG: kg, Stages: openStages(), Limit: ingest.MaxRunListLimit}
	for {
		runs, err := record.ListRuns(ctx, f)
		if err != nil {
			return 0, err
		}
		for _, r := range runs {
			if r.No != except && r.Stage != ingest.RunAwaitingConfirmation && r.SetHash != set.Hash && (r.SetHash == (kernel.Hash{}) || r.SetNo <= set.No) {
				return r.No, nil
			}
		}
		if len(runs) < f.PageLimit() {
			return 0, nil
		}
		f.Before = runs[len(runs)-1].No
	}
}

// bringingKGs is the store of the KGs as the writer of a run that holds a set sees it: a lease the store refuses because the KG writes
// with another set (graph.CodeLeaseDefinitionsDiffer) brings the KG to the set of the run once and is asked for once more. The run holds
// the gate of its KG then, so no other run of the KG is waited for: a run that is not at work applies after this one, with the set the KG
// writes with then. What the bringing says (a lease another holds, a KG ahead, a KG that cannot be brought) is what the request ends with,
// so the runner waits for the first and ends the run for the others (ADR-0156).
type bringingKGs struct {
	KGs
	j *job
}

// AcquireLease implements graph.Writer.
func (b *bringingKGs) AcquireLease(ctx context.Context, req graph.LeaseRequest) (graph.Lease, error) {
	l, err := b.KGs.AcquireLease(ctx, req)
	if kernel.CodeOf(err) != graph.CodeLeaseDefinitionsDiffer {
		return l, err
	}
	if err := b.j.held.Bring(ctx, b.j.setup, req.KG); err != nil {
		return graph.Lease{}, err
	}
	return b.KGs.AcquireLease(ctx, req)
}
