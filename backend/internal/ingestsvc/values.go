package ingestsvc

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// ObjectValues makes the values of the objects the groups name from the records that stand under the objects of under, by the rule a run makes them by (ADR-0255 decision 3):
// the same plans of the sources, the same election among the lines of an object, the same hashes. It reads the KG and the stored records and writes nothing, and it needs no
// run: a split of a merge uses it to give both objects the values their own records give, at the moment it is applied. An object it cannot make the values of is Made false.
func (s *Service) ObjectValues(ctx context.Context, kg graph.KGID, under []string, groups []ingest.ValueGroup) ([]ingest.GroupValues, error) {
	if err := s.open(); err != nil {
		return nil, err
	}
	store, ok := s.cfg.Store.(ingest.RecordsUnder)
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
	keys, err := s.keysOf(ctx, kg)
	if err != nil {
		return nil, err
	}
	rec, err := store.RecordsUnder(ctx, kg, under)
	if err != nil {
		return nil, err
	}
	return bundle.ObjectMaker(keys, kg, s.cfg.Clock.Now()).ComputeGroups(rec, groups)
}
