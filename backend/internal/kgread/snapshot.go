package kgread

import (
	"context"
	"errors"

	"github.com/ysk6506/praxium/backend/internal/query"
)

// snapshotReads is the Reader of a server that has no query schema to read from: the memory and the file store of the development modes, which keep
// the KG as snapshots in the process. It reads them with the engine of the snapshots, as the built-in reads were made before ADR-0198, and it is a
// stand-in until the stage of ADR-0080 that takes these stores away. It has no read of the reachable set (that is a statement of the query schema).
type snapshotReads struct {
	engine *query.Engine
}

func (r snapshotReads) Find(ctx context.Context, who Who, in query.FindInput) (query.Answer[query.FindData], error) {
	return r.engine.Find(ctx, in, who.Filter)
}

func (r snapshotReads) Get(ctx context.Context, who Who, in query.GetInput) (query.Answer[query.GetData], error) {
	return r.engine.Get(ctx, in, who.Filter)
}

func (r snapshotReads) Neighbors(ctx context.Context, who Who, in query.NeighborsInput) (query.Answer[query.NeighborsData], error) {
	return r.engine.Neighbors(ctx, in, who.Filter)
}

func (r snapshotReads) Reach(context.Context, Who, query.ReachInput) (query.Answer[query.ReachData], error) {
	return query.Answer[query.ReachData]{}, errors.New("the snapshots of the store give no reachable set")
}

func (r snapshotReads) BatchGet(ctx context.Context, who Who, in query.BatchGetInput) (query.Answer[query.BatchGetData], error) {
	return r.engine.BatchGet(ctx, in, who.Filter)
}
