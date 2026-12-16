package ingestsvc

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// BundleStore is what the bundle of the plans of a KG reads of the record of runs.
type BundleStore interface {
	SourcesOf(ctx context.Context, kg graph.KGID) (map[string]int64, error)
	AppliedSources(ctx context.Context, kg graph.KGID) (map[string]bool, error)
}

// NewBundle makes the bundle of the plans of the sources put to the KG (see Service.bundle); why tells why a source that is not collected is not (a trial ingest
// makes the bundle of its flow the same way, over the record of its own).
func NewBundle(ctx context.Context, store BundleStore, kg graph.KGID, source string, plans []*ingest.Plan, why func(ingest.Source) string) (*ingest.PlanBundle, error) {
	nos, err := store.SourcesOf(ctx, kg)
	if err != nil {
		return nil, err
	}
	applied, err := store.AppliedSources(ctx, kg)
	if err != nil {
		return nil, err
	}
	byID, kept := map[string]*ingest.Plan{}, map[string]int64{}
	var uncollected []*ingest.Plan
	reasons := map[string]string{}
	for _, p := range plans {
		id := p.Source.ID
		if no, ok := nos[id]; ok {
			byID[id], kept[id] = p, no
		}
		if applied[id] || id == source {
			continue
		}
		uncollected = append(uncollected, p)
		reasons[id] = why(p.Source)
	}
	b, err := ingest.NewPlanBundleByID(byID, kept)
	if err != nil {
		return nil, err
	}
	return b.WithUncollectedBecause(uncollected, reasons), nil
}
