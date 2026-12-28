package observe

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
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
	// Waiting counts the rows of a KG that wait for a source that is not collected, as they are now; without it they are added up from the newest report of each source.
	Waiting func(ctx context.Context, kg graph.KGID) ([]ingest.WaitingFor, error)
	// OnSignals is told the signals that were just kept, in the order they were: the place the events of the metrics that moved are made from (ADR-0224). It runs on the
	// goroutine of the call, may not fail it and must be quick.
	OnSignals func([]Signal)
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
	return s.keepSignals(ctx, sig)
}

// keepSignals keeps signals and tells OnSignals of those that were kept.
func (s *Service) keepSignals(ctx context.Context, sig []Signal) error {
	if err := s.cfg.Store.AppendSignals(ctx, sig); err != nil {
		return err
	}
	if s.cfg.OnSignals != nil && len(sig) > 0 {
		s.cfg.OnSignals(sig)
	}
	return nil
}

// RecordStream writes the signals of a minute of a stream (ADR-0228).
func (s *Service) RecordStream(ctx context.Context, f StreamFacts) error {
	sig := FromStream(f)
	if len(sig) == 0 {
		return nil
	}
	return s.cfg.Store.AppendSignals(ctx, sig)
}

// RecordKafka keeps the signals of a minute of the consumer of a Kafka source of a KG (ADR-0231).
func (s *Service) RecordKafka(ctx context.Context, kgRef string, f KafkaFacts) error {
	kg, err := s.KG(ctx, kgRef)
	if err != nil {
		return err
	}
	f.KG = kg.ID.String()
	sig := FromKafka(f)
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
	in, err := s.evalInput(ctx, id)
	if err != nil {
		return none, err
	}
	res := Evaluate(in)
	if err := s.keepSignals(ctx, res.Signals); err != nil {
		return none, err
	}
	if err := s.cfg.Store.AppendJudgements(ctx, res.Judgements); err != nil {
		return none, err
	}
	res.Transitions, err = s.cfg.Store.ReplaceHealth(ctx, id, res.Rows, in.Now)
	if err != nil {
		return none, err
	}
	if s.cfg.OnTransition != nil && len(res.Transitions) > 0 {
		s.cfg.OnTransition(res.Transitions)
	}
	return res, nil
}

// evalInput reads what an evaluation judges by: the definitions, the newest signals and the judgements of the last period.
func (s *Service) evalInput(ctx context.Context, kg string) (EvalInput, error) {
	g, err := s.cfg.Defs.Lineage(ctx)
	if err != nil {
		return EvalInput{}, err
	}
	sources, err := s.cfg.Defs.Sources(ctx)
	if err != nil {
		return EvalInput{}, err
	}
	objs, err := s.cfg.Defs.Objectives(ctx)
	if err != nil {
		return EvalInput{}, err
	}
	facts, err := LoadFacts(ctx, s.cfg.Store, kg)
	if err != nil {
		return EvalInput{}, err
	}
	now := s.cfg.Clock.Now().UTC()
	hist, err := s.cfg.Store.Judgements(ctx, kg, "", now.Add(-366*24*time.Hour))
	if err != nil {
		return EvalInput{}, err
	}
	return EvalInput{KG: kg, Now: now, Set: g.SetNo, Graph: g, Sources: sources, Objectives: objs, Facts: facts, History: hist}, nil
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
		if err != nil || len(have) > 0 {
			return nil, err
		}
	}
	version := s.versionAt(ctx, kg.ID, seq)
	snap, err := s.cfg.Reader.Snapshot(ctx, graph.ReadPoint{KG: kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		return nil, err
	}
	conflicts, err := s.sourceConflicts(ctx, id)
	if err != nil {
		return nil, err
	}
	out, err := Measure(ctx, snap, MeasureInput{KG: id, At: s.cfg.Clock.Now().UTC(), Seq: snap.Info().Seq, Version: version, Registry: s.cfg.Registry(), Conflicts: conflicts})
	if errors.Is(err, ErrHeadBusy) {
		return nil, nil // the head is being written: the next round measures it
	}
	if err != nil {
		return nil, err
	}
	return out, s.keepSignals(ctx, out)
}

// versionAt is the id of the sealed version the KG is at when the change number is its seal, else nothing.
func (s *Service) versionAt(ctx context.Context, kg graph.KGID, seq int64) string {
	vs, err := s.cfg.Reader.Versions(ctx, kg)
	if err != nil || len(vs) == 0 || vs[len(vs)-1].SealedSeq != seq {
		return ""
	}
	return vs[len(vs)-1].ID.String()
}

// sourceConflicts is the records the newest runs gave up for a conflict between sources.
func (s *Service) sourceConflicts(ctx context.Context, kg string) (int64, error) {
	latest, err := s.cfg.Store.LatestSignals(ctx, kg, MProblemRecords, ResPipeline, WindowRun)
	if err != nil {
		return 0, err
	}
	var n int64
	for _, l := range latest {
		if l.Detail == "source_conflict" {
			n += l.Num
		}
	}
	return n, nil
}

// lens is how one caller looks at the observability: the scope it reads by and the lineage the scope reads what a type is made of from (read once, and only
// when the scope is not the whole).
type lens struct {
	sc Scope
	g  *lineage.Graph
}

func (s *Service) lens(ctx context.Context, sc Scope) lens {
	l := lens{sc: sc}
	if !sc.Whole() && s.cfg.Defs != nil {
		l.g, _ = s.cfg.Defs.Lineage(ctx)
	}
	return l
}

// sees says whether the caller sees the resource.
func (l lens) sees(kind, id string) bool { return l.sc.Whole() || l.sc.Visible(kind, id, l.g) }

// counts says whether the caller reads the numbers made over the rows of the resource (rowcut.go).
func (l lens) counts(kind, id string) bool { return l.sc.Whole() || l.sc.Counts(kind, id, l.g) }

// point says whether the caller reads the point of a signal: it sees the resource and, for a metric made over rows or records, the numbers of it.
func (l lens) point(sg Signal) bool {
	if !l.sees(sg.Kind, sg.ID) {
		return false
	}
	return !l.sc.Narrow() || !AggregateMetric(sg.Metric) || l.counts(sg.Kind, sg.ID)
}

// refuses says whether the caller that names a resource and asks for metrics of the rows of it, which it may not read the numbers of, is refused. A caller that
// asks for no metric of its own is given the ones it may read.
func (l lens) refuses(kind, id string, asked []string) bool {
	if !l.sc.Narrow() || kind == "" || !l.sees(kind, id) || l.counts(kind, id) {
		return false
	}
	for _, m := range asked {
		if AggregateMetric(m) {
			return true
		}
	}
	return false
}

// CodeRowScope is the refusal of a number made over rows or records to a caller whose grants do not let it read all of what they are made of: they cut the
// rows by object conditions, or the resource is made into a type that the caller does not read.
const CodeRowScope kernel.Code = "row_scope_aggregate"

func rowScopeRefusal(kind, id string) error {
	return kernel.Errorf(CodeRowScope, "the numbers of %s %s are made over rows or records that the grants of the caller do not all cover", kind, id)
}

// visibility gives the function that says whether a caller sees a resource.
func (s *Service) visibility(ctx context.Context, sc Scope) func(kind, id string) bool {
	return s.lens(ctx, sc).sees
}

// HealthView is the health a caller sees: the rows it reads, how many there are of each state among them, and whether some were hidden from it (how many
// only when the scope may tell).
type HealthView struct {
	KG      string
	Rows    []Health
	ByState map[string]int
	Hidden  *int
	AnyHid  bool
	// Waiting is the rows of the KG that wait for a source that is not collected, by that source; nil for a caller that does not see the whole KG.
	Waiting []WaitingRows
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
	l := s.lens(ctx, sc)
	vis := l.sees
	v := HealthView{KG: kg.ID.String(), ByState: map[string]int{}}
	hidden := 0
	for _, r := range rows {
		if !vis(r.Kind, r.ID) {
			hidden++
			continue
		}
		r.Causes = s.visibleCauses(r.Causes, vis)
		if sc.Narrow() && !l.counts(r.Kind, r.ID) {
			r = r.withoutCounts()
		}
		v.Rows = append(v.Rows, r)
		v.ByState[r.State]++
	}
	v.AnyHid = hidden > 0
	if sc.Exact() {
		v.Hidden = &hidden
		if v.Waiting, err = s.waiting(ctx, kg.ID); err != nil {
			return HealthView{}, err
		}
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
func (s *Service) Hint(ctx context.Context, kgRef string, reads []Read, brief bool, sc Scope) (Hint, error) {
	kg, err := s.KG(ctx, kgRef)
	if err != nil {
		return Hint{}, err
	}
	rows, err := s.cfg.Store.Health(ctx, kg.ID.String())
	if err != nil {
		return Hint{}, err
	}
	if sc.Narrow() {
		l := s.lens(ctx, sc)
		for i, r := range rows {
			if !l.counts(r.Kind, r.ID) {
				rows[i] = r.withoutCounts()
			}
		}
	}
	return HintOf(rows, reads, brief), nil
}

// Sight is how one caller looks at the resources of the observability: whether it sees a resource, reads the numbers made over the rows of it, and may be told
// how many are hidden from it. Other units that tell something about resources (the alerts) judge what a caller sees by this and by nothing of their own
// (ADR-0203 decision 8).
type Sight struct{ l lens }

// Sight makes the sight of a caller from its scope.
func (s *Service) Sight(ctx context.Context, sc Scope) Sight { return Sight{l: s.lens(ctx, sc)} }

// Sees says whether the caller sees the resource.
func (x Sight) Sees(kind, id string) bool { return x.l.sees(kind, id) }

// Point says whether the caller reads the points of a metric of the resource: the judgement every read of the signals makes (ADR-0203, ADR-0213), which the
// events of the metrics that changed make too (ADR-0224).
func (x Sight) Point(metric, kind, id string) bool {
	return x.l.point(Signal{Metric: metric, Kind: kind, ID: id})
}

// Counts says whether the caller reads the numbers made over the rows of the resource.
func (x Sight) Counts(kind, id string) bool { return x.l.counts(kind, id) }

// Exact says whether the number of what is hidden may be told.
func (x Sight) Exact() bool { return x.l.sc.Exact() }

// RowCut says that the grants of the caller cut the rows of some type by object conditions.
func (x Sight) RowCut() bool { return x.l.sc.RowCut() }
