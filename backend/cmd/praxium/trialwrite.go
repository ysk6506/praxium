package main

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What a trial's flow is given in place of the writer of a KG (ADR-0245). The flow of a run writes to the KG only after its review, and a trial never gets there;
// should it ever be asked to write, these refuse, so that the trial cannot change a KG even by a mistake of the flow.

// errTrialWrites is what a write of a trial to a KG is refused with.
var errTrialWrites = kernel.Errorf(kernel.CodeInternal, "a trial ingest writes nothing to a KG")

// trialGraph is the store of the KG the flow of a trial reads: the KG as it is, and no lease and no apply.
type trialGraph struct{ kgs graph.Store }

var _ ingest.FlowGraph = trialGraph{}

func (g trialGraph) GetKG(ctx context.Context, ref string) (graph.KG, error) {
	return g.kgs.GetKG(ctx, ref)
}

func (trialGraph) RenewLease(context.Context, graph.Lease, time.Duration, time.Time) (graph.Lease, error) {
	return graph.Lease{}, errTrialWrites
}

func (trialGraph) StagedProgress(context.Context, graph.StagedApply) (graph.StagedProgress, error) {
	return graph.StagedProgress{}, errTrialWrites
}

func (trialGraph) ApplyStagedChunk(context.Context, graph.StagedApply, graph.StagedProgress) (graph.StagedProgress, error) {
	return graph.StagedProgress{}, errTrialWrites
}

func (trialGraph) ApplyStagedVolatile(context.Context, graph.StagedVolatile) (graph.StagedVolatileStep, error) {
	return graph.StagedVolatileStep{}, errTrialWrites
}

// trialWriter is the writer of the KG of the flow of a trial: it has no lease to give.
type trialWriter struct{}

var _ ingest.KGApplier = trialWriter{}

func (trialWriter) Acquire(context.Context, graph.KGID) (graph.Lease, error) {
	return graph.Lease{}, errTrialWrites
}

func (trialWriter) Release(context.Context, graph.Lease) error { return errTrialWrites }

func (trialWriter) Abandon(context.Context, graph.KGID, graph.Lease) error { return errTrialWrites }

func (trialWriter) Seal(context.Context, graph.KGID, graph.Lease, graph.SealKind) (graph.SealResult, error) {
	return graph.SealResult{}, errTrialWrites
}
