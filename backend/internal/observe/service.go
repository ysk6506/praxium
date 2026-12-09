package observe

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/lineage"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Definitions is what the observability reads of the definitions the server holds: the lineage of the head, the sources with their schedule, and the
// objectives. The composition root implements it over the definition store.
type Definitions interface {
	Lineage(ctx context.Context) (*lineage.Graph, error)
	Sources(ctx context.Context) ([]SourceInfo, error)
	Objectives(ctx context.Context) ([]Objective, error)
}

// KGs resolves the name a caller gives a KG (its id, its name or main).
type KGs interface {
	GetKG(ctx context.Context, ref string) (graph.KG, error)
}

// Config is what a Service is made of. Defs and Reader may be nil: a server with no definitions evaluates no health, and one with no reader measures no
// quality; what the signals say can still be read.
type Config struct {
	Store Store
	Defs  Definitions
	KGs   KGs
	// Reader reads the snapshots of the KG for the quality and says where its head is and which versions are sealed.
	Reader   graph.Reader
	Registry func() *model.Registry
	Clock    kernel.Clock
	Log      *slog.Logger
	// OnTransition is told the transitions of the health an evaluation made, in order: the place the alerts take them from (ADR-0203 decision 9). It runs on the
	// goroutine of the evaluation, may not fail it and keeps its own failures.
	OnTransition func([]Transition)
}

// Service is the observability of the product. It is safe for concurrent use.
type Service struct {
	cfg Config
	mu  sync.Mutex
}

// New makes the service.
func New(cfg Config) *Service {
	if cfg.Clock == nil {
		cfg.Clock = kernel.SystemClock{}
	}
	return &Service{cfg: cfg}
}

// Store is the store the service keeps its rows in.
func (s *Service) Store() Store { return s.cfg.Store }

// CanEvaluate says whether the service has the definitions the health is judged from.
func (s *Service) CanEvaluate() bool { return s.cfg.Defs != nil }

// CanMeasure says whether the service can read a KG to measure its quality.
func (s *Service) CanMeasure() bool { return s.cfg.Reader != nil && s.cfg.Registry != nil }

// KG resolves the name of a KG to its id.
func (s *Service) KG(ctx context.Context, ref string) (graph.KG, error) {
	if s.cfg.KGs == nil {
		return graph.KG{}, kernel.Errorf(kernel.CodeNotFound, "the server has no catalog of KGs")
	}
	if ref == "" {
		ref = graph.MainAlias
	}
	return s.cfg.KGs.GetKG(ctx, ref)
}

// Record writes the signals of a run (REQ-180).
func (s *Service) Record(ctx context.Context, f RunFacts) error {
	sig := FromRun(f)
	if len(sig) == 0 {
		return nil
	}
	return s.cfg.Store.AppendSignals(ctx, sig)
}

// Evaluate judges the objectives and the health of a KG from the signals and the lineage, keeps them and tells the transitions to OnTransition.
func (s *Service) Evaluate(ctx context.Context, kgRef string) (EvalResult, error) {
	var none EvalResult
	if s.cfg.Defs == nil {
		return none, kernel.Errorf(kernel.CodeNotFound, "the server holds no definitions to judge the health by")
	}
	kg, err := s.KG(ctx, kgRef)
	if err != nil {
		return none, err
	}
	id := kg.ID.String()
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.cfg.Defs.Lineage(ctx)
	if err != nil {
		return none, err
	}
	sources, err := s.cfg.Defs.Sources(ctx)
	if err != nil {
		return none, err
	}
	objs, err := s.cfg.Defs.Objectives(ctx)
	if err != nil {
		return none, err
	}
	facts, err := LoadFacts(ctx, s.cfg.Store, id)
	if err != nil {
		return none, err
	}
	now := s.cfg.Clock.Now().UTC()
	hist, err := s.cfg.Store.Judgements(ctx, id, "", now.Add(-366*24*time.Hour))
	if err != nil {
		return none, err
	}
	res := Evaluate(EvalInput{KG: id, Now: now, Set: g.SetNo, Graph: g, Sources: sources, Objectives: objs, Facts: facts, History: hist})
	if err := s.cfg.Store.AppendSignals(ctx, res.Signals); err != nil {
		return none, err
	}
	if err := s.cfg.Store.AppendJudgements(ctx, res.Judgements); err != nil {
		return none, err
	}
	res.Transitions, err = s.cfg.Store.ReplaceHealth(ctx, id, res.Rows, now)
	if err != nil {
		return none, err
	}
	if s.cfg.OnTransition != nil && len(res.Transitions) > 0 {
		s.cfg.OnTransition(res.Transitions)
	}
	return res, nil
}

// MeasureQuality measures the quality of the head of a KG and keeps it for the change number the head is at (and the sealed version, when the head is one).
// A head that was measured already is not measured again: force makes a new point.
func (s *Service) MeasureQuality(ctx context.Context, kgRef string, force bool) ([]Signal, error) {
	if !s.CanMeasure() {
		return nil, kernel.Errorf(kernel.CodeNotFound, "the server cannot read a KG to measure its quality")
	}
	kg, err := s.KG(ctx, kgRef)
	if err != nil {
		return nil, err
	}
	id := kg.ID.String()
	head, err := s.cfg.Reader.Head(ctx, kg.ID)
	if err != nil {
		return nil, err
	}
	seq := head.ReadableThrough
	if !force {
		have, err := s.cfg.Store.Signals(ctx, SignalQuery{KG: id, Metrics: []string{MObjectsTotal}, Window: WindowVersion, Seq: seq, Limit: 1})
		if err != nil {
			return nil, err
		}
		if len(have) > 0 {
			return nil, nil
		}
	}
	version := ""
	if vs, err := s.cfg.Reader.Versions(ctx, kg.ID); err == nil && len(vs) > 0 && vs[len(vs)-1].SealedSeq == seq {
		version = vs[len(vs)-1].ID.String()
	}
	snap, err := s.cfg.Reader.Snapshot(ctx, graph.ReadPoint{KG: kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		return nil, err
	}
	var conflicts int64
	latest, err := s.cfg.Store.LatestSignals(ctx, id, MProblemRecords, ResPipeline, WindowRun)
	if err != nil {
		return nil, err
	}
	for _, l := range latest {
		if l.Detail == "source_conflict" {
			conflicts += l.Num
		}
	}
	out, err := Measure(ctx, snap, MeasureInput{KG: id, At: s.cfg.Clock.Now().UTC(), Seq: snap.Info().Seq, Version: version, Registry: s.cfg.Registry(), Conflicts: conflicts})
	if err != nil {
		return nil, err
	}
	return out, s.cfg.Store.AppendSignals(ctx, out)
}

// visibility gives the function that says whether a caller sees a resource; the lineage is read once and only when the scope is not the whole.
func (s *Service) visibility(ctx context.Context, sc Scope) func(kind, id string) bool {
	if sc.Whole() {
		return func(string, string) bool { return true }
	}
	var g *lineage.Graph
	if s.cfg.Defs != nil {
		g, _ = s.cfg.Defs.Lineage(ctx)
	}
	return func(kind, id string) bool { return sc.Visible(kind, id, g) }
}

// HealthView is the health a caller sees: the rows it reads, how many there are of each state among them, and whether some were hidden from it (how many
// only when the scope may tell).
type HealthView struct {
	KG      string
	Rows    []Health
	ByState map[string]int
	Hidden  *int
	AnyHid  bool
}

// Health reads the health of a KG for the scope.
func (s *Service) Health(ctx context.Context, kgRef string, sc Scope) (HealthView, error) {
	kg, err := s.KG(ctx, kgRef)
	if err != nil {
		return HealthView{}, err
	}
	rows, err := s.cfg.Store.Health(ctx, kg.ID.String())
	if err != nil {
		return HealthView{}, err
	}
	vis := s.visibility(ctx, sc)
	v := HealthView{KG: kg.ID.String(), ByState: map[string]int{}}
	hidden := 0
	for _, r := range rows {
		if !vis(r.Kind, r.ID) {
			hidden++
			continue
		}
		r.Causes = s.visibleCauses(r.Causes, vis)
		v.Rows = append(v.Rows, r)
		v.ByState[r.State]++
	}
	v.AnyHid = hidden > 0
	if sc.Exact() {
		v.Hidden = &hidden
	}
	return v, nil
}

// visibleCauses drops the root causes the caller may not see: a cause of a state is only told when the resource it names is seen.
func (s *Service) visibleCauses(in []CauseRef, vis func(kind, id string) bool) []CauseRef {
	out := make([]CauseRef, 0, len(in))
	for _, c := range in {
		if vis(c.Kind, c.ID) {
			out = append(out, c)
		}
	}
	return out
}

// Ref names a resource with its state.
type Ref struct {
	Kind  string `json:"resource_kind"`
	ID    string `json:"resource_id"`
	State string `json:"health_state"`
}

// HealthDetail is one resource with what is made of it: the resources it makes affected or not, by the lineage, as far as the caller sees.
type HealthDetail struct {
	Row        Health
	Downstream []Ref
	// ByKind counts the downstream resources by kind.
	ByKind map[string]int
}

// Detail reads the health of one resource with what is downstream of it. A resource that has no row, or that the caller does not see, is not found.
func (s *Service) Detail(ctx context.Context, kgRef, kind, id string, sc Scope) (HealthDetail, error) {
	v, err := s.Health(ctx, kgRef, sc)
	if err != nil {
		return HealthDetail{}, err
	}
	by := map[[2]string]Health{}
	for _, r := range v.Rows {
		by[[2]string{r.Kind, r.ID}] = r
	}
	row, ok := by[[2]string{kind, id}]
	if !ok {
		return HealthDetail{}, kernel.Errorf(kernel.CodeNotFound, "there is no health of %s %s", kind, id)
	}
	d := HealthDetail{Row: row, Downstream: []Ref{}, ByKind: map[string]int{}}
	if s.cfg.Defs != nil {
		if g, err := s.cfg.Defs.Lineage(ctx); err == nil {
			for _, n := range g.Reach(NodeID(kind, id), lineage.Down) {
				node, _ := g.Node(n)
				k, rid := healthKind(node)
				if r, ok := by[[2]string{k, rid}]; ok && k != "" {
					d.Downstream = append(d.Downstream, Ref{Kind: k, ID: rid, State: r.State})
					d.ByKind[k]++
				}
			}
		}
	}
	return d, nil
}

// Hint makes the hint of an answer from the stored health of the KG, for what the answer read. A server that has judged no health gives a hint that knows
// nothing.
func (s *Service) Hint(ctx context.Context, kgRef string, reads []Read, brief bool) (Hint, error) {
	kg, err := s.KG(ctx, kgRef)
	if err != nil {
		return Hint{}, err
	}
	rows, err := s.cfg.Store.Health(ctx, kg.ID.String())
	if err != nil {
		return Hint{}, err
	}
	return HintOf(rows, reads, brief), nil
}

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
	metrics := q.Metrics
	if len(metrics) == 0 {
		metrics = QualityMetrics
	}
	for _, m := range metrics {
		if def, ok := MetricByName(m); !ok || def.Window != WindowVersion && m != MFreshnessAge {
			return QualityAnswer{}, kernel.Errorf(kernel.CodeInvalidValue, "%q is not a metric of the quality of a KG", m)
		}
	}
	sigs, err := s.cfg.Store.Signals(ctx, SignalQuery{KG: kg.ID.String(), Kind: q.Kind, ID: q.ID, Metrics: metrics, Since: q.Since, Until: q.Until, Limit: MaxSignals})
	if err != nil {
		return QualityAnswer{}, err
	}
	vis := s.visibility(ctx, sc)
	ans := QualityAnswer{KG: kg.ID.String(), Series: []Series{}, Measured: []Measured{}}
	type key struct{ kind, id, detail, metric string }
	byKey := map[key]*Series{}
	var order []key
	seenPoint := map[int64]bool{}
	for _, sg := range sigs {
		if !vis(sg.Kind, sg.ID) {
			ans.AnyHid = true
			continue
		}
		k := key{sg.Kind, sg.ID, sg.Detail, sg.Metric}
		ser := byKey[k]
		if ser == nil {
			ser = &Series{Kind: sg.Kind, ID: sg.ID, Detail: sg.Detail, Metric: sg.Metric, Points: []Point{}}
			byKey[k] = ser
			order = append(order, k)
		}
		ser.Points = append(ser.Points, Point{At: sg.At, Seq: sg.Seq, Version: sg.Version, Value: sg.Value, Num: sg.Num, Den: sg.Den})
		if sg.Window == WindowVersion && !seenPoint[sg.Seq] {
			seenPoint[sg.Seq] = true
			ans.Measured = append(ans.Measured, Measured{At: sg.At, Seq: sg.Seq, Version: sg.Version})
		}
	}
	sort.Slice(ans.Measured, func(i, j int) bool { return ans.Measured[i].Seq > ans.Measured[j].Seq })
	limit := q.Limit
	if limit < 1 {
		limit = 50
	}
	for _, k := range order {
		ser := byKey[k]
		if len(ser.Points) > limit {
			ser.Points = ser.Points[len(ser.Points)-limit:]
		}
		if q.Compare && len(ser.Points) >= 2 {
			last, prev := ser.Points[len(ser.Points)-1], ser.Points[len(ser.Points)-2]
			ser.Compare = &Comparison{Previous: prev, Delta: last.Value - prev.Value}
		}
		ans.Series = append(ans.Series, *ser)
	}
	sort.SliceStable(ans.Series, func(i, j int) bool {
		a, b := ans.Series[i], ans.Series[j]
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
	return ans, nil
}

// ObjectiveView is an objective with where it stands.
type ObjectiveView struct {
	Status Status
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
	vis := s.visibility(ctx, sc)
	SortObjectives(objs)
	out := []Status{}
	for _, o := range objs {
		if !vis(o.Target.Kind, o.Target.ID) {
			continue
		}
		out = append(out, StatusOf(o, historyOf(hist, o.ID), now))
	}
	return out, nil
}

// SeriesQuery reads the raw points of the metrics (POST /v1/metrics/query).
type SeriesQuery struct {
	KG      string
	Kind    string
	ID      string
	Metrics []string
	Detail  string
	Since   time.Time
	Until   time.Time
	Limit   int
}

// Signals reads the points the caller sees, newest first.
func (s *Service) Signals(ctx context.Context, q SeriesQuery, sc Scope) (points []Signal, truncated bool, err error) {
	kg, err := s.KG(ctx, q.KG)
	if err != nil {
		return nil, false, err
	}
	limit := q.Limit
	if limit < 1 || limit > 1000 {
		limit = 200
	}
	got, err := s.cfg.Store.Signals(ctx, SignalQuery{KG: kg.ID.String(), Kind: q.Kind, ID: q.ID, Metrics: q.Metrics, Detail: q.Detail, Since: q.Since, Until: q.Until, Newest: true, Limit: MaxSignals})
	if err != nil {
		return nil, false, err
	}
	vis := s.visibility(ctx, sc)
	points = []Signal{}
	for _, sg := range got {
		if !vis(sg.Kind, sg.ID) {
			continue
		}
		if len(points) == limit {
			return points, true, nil
		}
		points = append(points, sg)
	}
	return points, false, nil
}
