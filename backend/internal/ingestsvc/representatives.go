package ingestsvc

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// Representatives are the representative records of objects of a KG, at most most for each (ADR-0266 decision 4), with the feed of each named by its id. An object whose
// records are of a feed no source declares now has none for that record.
func (s *Service) Representatives(ctx context.Context, kg graph.KGID, objects []string, most int) (map[string][]ingest.ExceptionRecord, error) {
	if err := s.open(); err != nil {
		return nil, err
	}
	store, ok := s.cfg.Store.(ingest.Representing)
	if !ok {
		return nil, ingest.ErrNoRecords()
	}
	setup, err := s.cfg.Sources.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = setup.Close() }()
	bundle, err := s.bundle(ctx, kg, "", setup.Plans())
	if err != nil {
		return nil, err
	}
	found, err := store.Representatives(ctx, kg, objects, most)
	if err != nil {
		return nil, err
	}
	feeds := bundle.FeedIDs()
	out := make(map[string][]ingest.ExceptionRecord, len(found))
	for object, records := range found {
		for _, r := range records {
			if id, ok := feeds[[2]int64{r.SrcNo, int64(r.Feed)}]; ok {
				out[object] = append(out[object], ingest.ExceptionRecord{Feed: id, Hash: r.Hash})
			}
		}
	}
	return out, nil
}
