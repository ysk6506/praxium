package observe

import (
	"sort"
	"time"
)

// StreamFacts is what a stream did in one minute (ADR-0228): the events its source received and applied by dataset, the longest an applied event waited and how
// many runs of it failed. It is made from the counts of the service of the runs, which keeps them in memory, so that the runs of a stream that come every few
// seconds leave a point for each minute and not a set of signals for each run.
type StreamFacts struct {
	KG     string
	Source string
	// Minute is the start of the minute.
	Minute            time.Time
	Received, Applied map[string]int
	Chunks, Failed    int
	LagMax            time.Duration
}

// FromStream makes the signals of the minute of a stream: with no run (the number 0) and the start of the minute as the window, the points of the datasets
// that had events, the longest wait when a chunk was applied, and the failures when some run failed. A name that is not a safe id is left out, as the
// signals of a run leave it.
func FromStream(f StreamFacts) []Signal {
	if !SafeText(f.KG) || !SafeText(f.Source) {
		return nil
	}
	base := func(kind, id, metric string) Signal {
		return Signal{KG: f.KG, Kind: kind, ID: id, Metric: metric, Window: WindowRun, At: f.Minute}
	}
	var out []Signal
	for _, m := range []struct {
		metric string
		counts map[string]int
	}{{MStreamReceived, f.Received}, {MStreamApplied, f.Applied}} {
		names := make([]string, 0, len(m.counts))
		for ds := range m.counts {
			names = append(names, ds)
		}
		sort.Strings(names)
		for _, ds := range names {
			id := f.Source + "/" + ds
			if m.counts[ds] <= 0 || !SafeText(id) {
				continue
			}
			s := base(ResDataset, id, m.metric)
			s.Value, s.Num = float64(m.counts[ds]), int64(m.counts[ds])
			out = append(out, s)
		}
	}
	if f.Chunks > 0 {
		s := base(ResPipeline, f.Source, MStreamLag)
		s.Value = f.LagMax.Seconds()
		out = append(out, s)
	}
	if f.Failed > 0 {
		s := base(ResPipeline, f.Source, MStreamFailures)
		s.Value, s.Num = float64(f.Failed), int64(f.Failed)
		out = append(out, s)
	}
	return out
}
