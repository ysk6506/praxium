package observe

import (
	"context"
	"sort"
)

// WaitingRows is how many rows of the KG wait for one source that is not collected (ADR-0265): the rows of every source that the newest report of it says wait for that one. A
// row that waits for two sources is counted for each.
type WaitingRows struct {
	Source string `json:"source_id"`
	Reason string `json:"reason"`
	Rows   int64  `json:"rows"`
}

// waitingOfKG adds up what the newest report of each source says its rows wait for. A source that has been collected since a report was made is not waited for any more: its
// run read the rows that waited for it.
func (s *Service) waitingOfKG(ctx context.Context, kg string) ([]WaitingRows, error) {
	f := &Facts{Runs: map[string]*SourceRuns{}, Waiting: map[string][]WaitFact{}}
	if err := f.loadRuns(ctx, s.cfg.Store, kg); err != nil {
		return nil, err
	}
	if err := f.loadWaiting(ctx, s.cfg.Store, kg); err != nil {
		return nil, err
	}
	sum := map[[2]string]int64{}
	for _, waits := range f.Waiting {
		for _, w := range waits {
			if r := f.Runs[w.Source]; r == nil || r.Good == nil {
				sum[[2]string{w.Source, w.Reason}] += w.Count
			}
		}
	}
	out := make([]WaitingRows, 0, len(sum))
	for k, n := range sum {
		out = append(out, WaitingRows{Source: k[0], Reason: k[1], Rows: n})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Source < out[j].Source || out[i].Source == out[j].Source && out[i].Reason < out[j].Reason
	})
	return out, nil
}
