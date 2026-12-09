package ingestsvc

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// observedPages is how many pages of runs, newest first, ObservedThrough looks through for the sources of a KG.
const observedPages = 3

// ObservedThrough tells when each source of a KG was last read in full (query.Observer, ADR-0199 decision 3, REQ-108): the start of its
// newest full run that succeeded, by the id of the source. A value the source gave that did not change since was seen again then, though
// nothing was written for it. A source with no such run in the newest runs is not in the map; an incremental or a stream run says nothing of
// the records it did not read.
func (s *Service) ObservedThrough(ctx context.Context, kg graph.KGID) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	var before RunID
	for range observedPages {
		page, err := s.List(ctx, Filter{KG: kg.String(), Stages: []string{string(ingest.RunSucceeded)}, Before: before, Limit: ingest.MaxRunListLimit})
		if err != nil {
			return nil, err
		}
		for _, r := range page.Runs {
			if _, seen := out[r.Source]; !seen && r.Kind == ingest.RunKindFull {
				out[r.Source] = r.StartedAt
			}
		}
		if page.Next == 0 {
			break
		}
		before = page.Next
	}
	return out, nil
}
