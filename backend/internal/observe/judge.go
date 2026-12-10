package observe

import (
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/lineage"
)

// judgeObjectives judges every objective once against the newest signals, and gives the judgements with where each objective stands over its period
// when they are counted (data-observability.md 6).
func judgeObjectives(in EvalInput, f *Facts) ([]Judgement, []Status) {
	var js []Judgement
	var sts []Status
	for _, o := range in.Objectives {
		outcome, observed := judge(o, in, f)
		j := Judgement{KG: in.KG, Objective: o.ID, At: in.Now, Outcome: outcome, Observed: observed}
		js = append(js, j)
		hist := append(historyOf(in.History, o.ID), j)
		sts = append(sts, StatusOf(o, hist, in.Now))
	}
	return js, sts
}

func historyOf(all []Judgement, id string) []Judgement {
	var out []Judgement
	for _, j := range all {
		if j.Objective == id {
			out = append(out, j)
		}
	}
	return out
}

// judge says whether an objective is met now, and the number it saw (age in seconds, share, or records).
func judge(o Objective, in EvalInput, f *Facts) (outcome string, observed float64) {
	switch o.Kind {
	case ObjFreshness:
		return judgeFreshness(o, in, f)
	case ObjFillRate:
		return judgeFill(o, f)
	case ObjValidity, ObjVolume:
		return judgeFeed(o, in, f)
	}
	return Unjudged, 0
}

func judgeFreshness(o Objective, in EvalInput, f *Facts) (string, float64) {
	start := NodeID(o.Target.Kind, o.Target.ID)
	if n, ok := in.Graph.Node(start); !ok || n.ID == "" {
		return Unjudged, 0
	}
	var sources []string
	for _, up := range in.Graph.Reach(start, lineage.Up) {
		if n, _ := in.Graph.Node(up); n.Kind == lineage.NodeSource {
			sources = append(sources, n.Name)
		}
	}
	if len(sources) == 0 {
		return Unjudged, 0
	}
	var oldest time.Duration
	for _, s := range sources {
		r := f.Runs[s]
		if r == nil || r.Good == nil {
			return Unjudged, 0
		}
		if age := in.Now.Sub(r.Good.At); age > oldest {
			oldest = age
		}
	}
	if oldest <= o.Within {
		return Met, oldest.Seconds()
	}
	return Missed, oldest.Seconds()
}

func judgeFill(o Objective, f *Facts) (string, float64) {
	min := 2.0
	found := false
	for id, s := range f.Fill {
		if o.Target.Kind == ResAttribute && id != o.Target.ID || o.Target.Kind == ResObjectType && !strings.HasPrefix(id, o.Target.ID+".") {
			continue
		}
		found = true
		if s.Value < min {
			min = s.Value
		}
	}
	if !found {
		return Unjudged, 0
	}
	if min >= *o.Threshold.Min {
		return Met, min
	}
	return Missed, min
}

// judgeFeed judges a volume or a validity objective by the datasets the feed reads: its own, or the ones a refinement it reads is made of.
func judgeFeed(o Objective, in EvalInput, f *Facts) (string, float64) {
	start := "feed:" + o.Target.ID
	if n, ok := in.Graph.Node(start); !ok || n.ID == "" {
		return Unjudged, 0
	}
	records, problems, found := feedRecords(in.Graph, start, f)
	if !found {
		return Unjudged, 0
	}
	if o.Kind == ObjVolume {
		v := float64(records)
		if o.Threshold.Min != nil && v < *o.Threshold.Min || o.Threshold.Max != nil && v > *o.Threshold.Max {
			return Missed, v
		}
		return Met, v
	}
	if records == 0 {
		return Unjudged, 0
	}
	share := float64(problems) / float64(records)
	if share > *o.Threshold.Max {
		return Missed, share
	}
	return Met, share
}

// feedRecords adds up the records and the problem records of the datasets above a feed that the newest runs have facts of.
func feedRecords(g *lineage.Graph, feed string, f *Facts) (records, problems int64, found bool) {
	for _, up := range g.Reach(feed, lineage.Up) {
		n, _ := g.Node(up)
		if n.Kind != lineage.NodeDataset {
			continue
		}
		if d := f.Datasets[strings.TrimPrefix(n.ID, "dataset:")]; d != nil {
			found = true
			records += d.Records
			problems += d.Outcome["problem"]
		}
	}
	return records, problems, found
}
