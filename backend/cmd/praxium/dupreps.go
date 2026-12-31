package main

import (
	"context"
	"encoding/hex"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The representative records a decision keeps of the two objects of its pair (ADR-0266 decision 4).

// setRepresentatives is given by the service of the runs, which owns the plans of the sources: a decision keeps records of its objects by the ids of their feeds.
func (o *dupDesk) setRepresentatives(f func(context.Context, graph.KGID, []string, int) (map[string][]ingest.ExceptionRecord, error)) {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.representatives = f
	o.mu.Unlock()
}

// Representatives implements kgread.DuplicateRecordScout: the records of each of the two objects, as the row of a decision keeps them.
func (o *dupDesk) Representatives(ctx context.Context, kg graph.KGID, a, b string) ([]duplicates.ExceptionRecord, error) {
	o.mu.Lock()
	read := o.representatives
	o.mu.Unlock()
	if read == nil {
		return nil, nil
	}
	found, err := read(ctx, kg, []string{a, b}, duplicates.MaxRecordsPerObject)
	if err != nil {
		return nil, err
	}
	var out []duplicates.ExceptionRecord
	for _, object := range []string{a, b} {
		for _, r := range found[object] {
			out = append(out, duplicates.ExceptionRecord{Object: object, Feed: r.Feed, Hash: hex.EncodeToString(r.Hash[:])})
		}
	}
	return out, nil
}
