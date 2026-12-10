package observe

import (
	"context"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What the caller reads of the quality, the objectives and the raw points, for the scope it is let to read (ADR-0203 decision 8).

// QualityQuery picks the series of the quality of a KG: the metrics (the quality metrics when none), the resource, the time, and whether the newest point
// is compared with the one before it.
type QualityQuery struct {
	Metrics []string
	Kind    string
	ID      string
	Since   time.Time
	Until   time.Time
	// Limit is how many points of each series, newest kept (0 is 50).
	Limit   int
	Compare bool
}

// Point is one point of a series.
type Point struct {
	At      time.Time `json:"at"`
	Seq     int64     `json:"change_seq"`
	Version string    `json:"kg_version"`
	Value   float64   `json:"value"`
	Num     int64     `json:"numerator"`
	Den     int64     `json:"denominator"`
}

// Comparison is the newest point of a series with the one before it.
type Comparison struct {
	Previous Point   `json:"previous"`
	Delta    float64 `json:"delta"`
}

// Series is the points of one metric about one resource, oldest first.
type Series struct {
	Kind    string      `json:"resource_kind"`
	ID      string      `json:"resource_id"`
	Detail  string      `json:"detail_key"`
	Metric  string      `json:"metric"`
	Points  []Point     `json:"points"`
	Compare *Comparison `json:"compare"`
}

// Measured names a point the KG was measured at.
type Measured struct {
	At      time.Time `json:"at"`
	Seq     int64     `json:"change_seq"`
	Version string    `json:"kg_version"`
}

// QualityAnswer is the series the caller sees and the points the KG was measured at, newest first.
type QualityAnswer struct {
	KG       string
	Series   []Series
	Measured []Measured
	AnyHid   bool
}

// Quality reads the quality of a KG for the scope.
func (s *Service) Quality(ctx context.Context, kgRef string, q QualityQuery, sc Scope) (QualityAnswer, error) {
	kg, err := s.KG(ctx, kgRef)
	if err != nil {
		return QualityAnswer{}, err
	}
	metrics, err := qualityMetrics(q.Metrics)
	if err != nil {
		return QualityAnswer{}, err
	}
	sigs, err := s.cfg.Store.Signals(ctx, SignalQuery{KG: kg.ID.String(), Kind: q.Kind, ID: q.ID, Metrics: metrics, Since: q.Since, Until: q.Until, Limit: MaxSignals})
	if err != nil {
		return QualityAnswer{}, err
	}
	l := s.lens(ctx, sc)
	if l.refuses(q.Kind, q.ID, q.Metrics) {
		return QualityAnswer{}, rowScopeRefusal(q.Kind, q.ID)
	}
	ans := QualityAnswer{KG: kg.ID.String(), Series: []Series{}, Measured: []Measured{}}
	series := groupSeries(sigs, l.point, &ans)
	limit := q.Limit
	if limit < 1 {
		limit = 50
	}
	for _, ser := range series {
		if len(ser.Points) > limit {
			ser.Points = ser.Points[len(ser.Points)-limit:]
		}
		if q.Compare && len(ser.Points) >= 2 {
			last, prev := ser.Points[len(ser.Points)-1], ser.Points[len(ser.Points)-2]
			ser.Compare = &Comparison{Previous: prev, Delta: last.Value - prev.Value}
		}
		ans.Series = append(ans.Series, *ser)
	}
	sortSeries(ans.Series)
	return ans, nil
}

// qualityMetrics is the metrics asked for, or the quality metrics when none; each must be one that is measured of a KG.
func qualityMetrics(asked []string) ([]string, error) {
	if len(asked) == 0 {
		return QualityMetrics, nil
	}
	for _, m := range asked {
		if def, ok := MetricByName(m); !ok || def.Window != WindowVersion && m != MFreshnessAge {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "%q is not a metric of the quality of a KG", m)
		}
	}
	return asked, nil
}

// groupSeries groups the points the caller sees into series, in the order they first appear, and notes in the answer the points the KG was measured at and
// whether something was hidden.
func groupSeries(sigs []Signal, reads func(Signal) bool, ans *QualityAnswer) []*Series {
	type key struct{ kind, id, detail, metric string }
	byKey := map[key]*Series{}
	var order []*Series
	seenPoint := map[int64]bool{}
	for _, sg := range sigs {
		if !reads(sg) {
			ans.AnyHid = true
			continue
		}
		k := key{sg.Kind, sg.ID, sg.Detail, sg.Metric}
		ser := byKey[k]
		if ser == nil {
			ser = &Series{Kind: sg.Kind, ID: sg.ID, Detail: sg.Detail, Metric: sg.Metric, Points: []Point{}}
			byKey[k] = ser
			order = append(order, ser)
		}
		ser.Points = append(ser.Points, Point{At: sg.At, Seq: sg.Seq, Version: sg.Version, Value: sg.Value, Num: sg.Num, Den: sg.Den})
		if sg.Window == WindowVersion && !seenPoint[sg.Seq] {
			seenPoint[sg.Seq] = true
			ans.Measured = append(ans.Measured, Measured{At: sg.At, Seq: sg.Seq, Version: sg.Version})
		}
	}
	sort.Slice(ans.Measured, func(i, j int) bool { return ans.Measured[i].Seq > ans.Measured[j].Seq })
	return order
}

func sortSeries(list []Series) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.Metric != b.Metric {
			return a.Metric < b.Metric
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Detail < b.Detail
	})
}

// Objectives gives where each objective of the definitions stands over its period, for the objectives about what the caller sees.
func (s *Service) Objectives(ctx context.Context, kgRef string, sc Scope) ([]Status, error) {
	if s.cfg.Defs == nil {
		return []Status{}, nil
	}
	kg, err := s.KG(ctx, kgRef)
	if err != nil {
		return nil, err
	}
	objs, err := s.cfg.Defs.Objectives(ctx)
	if err != nil {
		return nil, err
	}
	now := s.cfg.Clock.Now().UTC()
	hist, err := s.cfg.Store.Judgements(ctx, kg.ID.String(), "", now.Add(-366*24*time.Hour))
	if err != nil {
		return nil, err
	}
	l := s.lens(ctx, sc)
	SortObjectives(objs)
	out := []Status{}
	for _, o := range objs {
		if !l.sees(o.Target.Kind, o.Target.ID) || sc.Narrow() && AggregateObjective(o.Kind) && !l.counts(o.Target.Kind, o.Target.ID) {
			continue
		}
		out = append(out, StatusOf(o, historyOf(hist, o.ID), now))
	}
	return out, nil
}

// SeriesQuery reads the raw points of the metrics (POST /v1/metrics:query).
type SeriesQuery struct {
	KG      string
	Kind    string
	ID      string
	Metrics []string
	Detail  string
	Since   time.Time
	Until   time.Time
	Limit   int
	// After is the place the page goes on from: the points that come after it in the newest first order (the last point of the page before).
	After *SignalPlace
}

// SignalPlace is the place of a point in the newest first order of the points: the time and run it was measured at, and the rest of its key.
type SignalPlace struct {
	At     time.Time
	Run    int64
	Kind   string
	ID     string
	Metric string
	Detail string
}

// PlaceOf is the place of a point.
func PlaceOf(s Signal) SignalPlace {
	return SignalPlace{At: s.At.UTC(), Run: s.Run, Kind: s.Kind, ID: s.ID, Metric: s.Metric, Detail: s.Detail}
}

// follows says whether the point comes after the place in the newest first order (the order of SortSignals).
func (p SignalPlace) follows(s Signal) bool {
	switch {
	case !s.At.Equal(p.At):
		return s.At.Before(p.At)
	case s.Run != p.Run:
		return s.Run < p.Run
	case s.Kind != p.Kind:
		return s.Kind > p.Kind
	case s.ID != p.ID:
		return s.ID > p.ID
	case s.Metric != p.Metric:
		return s.Metric > p.Metric
	}
	return s.Detail > p.Detail
}

// until is the end of the time the points are read from: the end the question names, or the time of the point a later page goes on after when that is earlier.
func (q SeriesQuery) until() time.Time {
	if q.After != nil && (q.Until.IsZero() || q.After.At.Before(q.Until)) {
		return q.After.At
	}
	return q.Until
}

// Signals reads the points the caller sees, newest first.
func (s *Service) Signals(ctx context.Context, q SeriesQuery, sc Scope) (points []Signal, truncated bool, err error) {
	kg, err := s.KG(ctx, q.KG)
	if err != nil {
		return nil, false, err
	}
	l := s.lens(ctx, sc)
	if l.refuses(q.Kind, q.ID, q.Metrics) {
		return nil, false, rowScopeRefusal(q.Kind, q.ID)
	}
	limit := q.Limit
	if limit < 1 || limit > 1000 {
		limit = 200
	}
	got, err := s.cfg.Store.Signals(ctx, SignalQuery{KG: kg.ID.String(), Kind: q.Kind, ID: q.ID, Metrics: q.Metrics, Detail: q.Detail, Since: q.Since, Until: q.until(), Newest: true, Limit: MaxSignals})
	if err != nil {
		return nil, false, err
	}
	points = []Signal{}
	for _, sg := range got {
		if !l.point(sg) || q.After != nil && !q.After.follows(sg) {
			continue
		}
		if len(points) == limit {
			return points, true, nil
		}
		points = append(points, sg)
	}
	return points, false, nil
}
