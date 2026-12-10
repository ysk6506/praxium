package observe

import (
	"sort"
	"time"
)

// KafkaFacts is what the consumers of a Kafka source did in one minute (ADR-0231): the messages passed over by dataset, the connections that failed, the lag of
// each dataset at the last look and the longest a message waited in its topic. The events the consumer handed to the stream are counted by the stream itself
// (StreamFacts), so they are not here.
type KafkaFacts struct {
	KG              string
	Source          string
	Minute          time.Time
	Problems        map[string]int
	ConnectFailures int
	Lag             map[string]int64
	ReadDelay       time.Duration
}

// FromKafka makes the signals of the minute of a consumer, with no run and the start of the minute as the window, as FromStream does. A point is made only for
// what the minute had: a lag that was looked at, a delay that was read, a problem or a failure. A name that is not a safe id is left out.
func FromKafka(f KafkaFacts) []Signal {
	if !SafeText(f.KG) || !SafeText(f.Source) {
		return nil
	}
	base := func(kind, id, metric string) Signal {
		return Signal{KG: f.KG, Kind: kind, ID: id, Metric: metric, Window: WindowRun, At: f.Minute}
	}
	var out []Signal
	names := make([]string, 0, len(f.Lag))
	for ds := range f.Lag {
		names = append(names, ds)
	}
	sort.Strings(names)
	for _, ds := range names {
		if id := f.Source + "/" + ds; SafeText(id) {
			s := base(ResDataset, id, MKafkaLag)
			s.Value, s.Num = float64(f.Lag[ds]), f.Lag[ds]
			out = append(out, s)
		}
	}
	names = names[:0]
	for ds := range f.Problems {
		names = append(names, ds)
	}
	sort.Strings(names)
	for _, ds := range names {
		if id := f.Source + "/" + ds; SafeText(id) && f.Problems[ds] > 0 {
			s := base(ResDataset, id, MKafkaProblems)
			s.Value, s.Num = float64(f.Problems[ds]), int64(f.Problems[ds])
			out = append(out, s)
		}
	}
	if f.ReadDelay > 0 {
		s := base(ResPipeline, f.Source, MKafkaReadDelay)
		s.Value = f.ReadDelay.Seconds()
		out = append(out, s)
	}
	if f.ConnectFailures > 0 {
		s := base(ResPipeline, f.Source, MKafkaConnectFailures)
		s.Value, s.Num = float64(f.ConnectFailures), int64(f.ConnectFailures)
		out = append(out, s)
	}
	return out
}
