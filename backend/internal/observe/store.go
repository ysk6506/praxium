package observe

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"
)

// The states of the health of a resource (data-observability.md 5.1).
const (
	Healthy          = "healthy"
	Degraded         = "degraded"
	Failing          = "failing"
	Paused           = "paused"
	Unknown          = "unknown"
	AffectedUpstream = "affected_upstream"
)

// Check is one thing the health of a resource was judged by: the name of the check of the closed list, the state it gave and the number it saw.
type Check struct {
	Name     string  `json:"check"`
	State    string  `json:"state"`
	Observed float64 `json:"observed"`
	// Threshold is the number the check compared it with (0 when it has none).
	Threshold float64 `json:"threshold"`
}

// CauseRef names a resource whose own state is the root cause of a state: nothing above it in the lineage is bad.
type CauseRef struct {
	Kind  string `json:"resource_kind"`
	ID    string `json:"resource_id"`
	Check string `json:"check"`
	State string `json:"state"`
}

// Health is the health of one resource in a KG (data-observability.md 5.1). State is the state of the resource, Own the state its own checks give. Since is
// when the state became what it is.
type Health struct {
	KG        string     `json:"kg"`
	Kind      string     `json:"resource_kind"`
	ID        string     `json:"resource_id"`
	State     string     `json:"health_state"`
	Own       string     `json:"own_state"`
	Checks    []Check    `json:"checks"`
	Causes    []CauseRef `json:"cause_refs"`
	Since     time.Time  `json:"since"`
	Evaluated time.Time  `json:"evaluated_at"`
	Set       int64      `json:"definition_set"`
}

// Bad says whether the state is one that makes what depends on it affected.
func Bad(state string) bool { return state == Failing || state == Degraded }

// Transition is a change of the state of a resource, kept in the order it was made. The alerts read it (ADR-0203 decision 9). A resource that appears in a state that
// is not bad is not a transition.
type Transition struct {
	Seq    int64      `json:"seq"`
	KG     string     `json:"kg"`
	Kind   string     `json:"resource_kind"`
	ID     string     `json:"resource_id"`
	From   string     `json:"from"`
	To     string     `json:"to"`
	At     time.Time  `json:"at"`
	Causes []CauseRef `json:"cause_refs"`
}

// The outcomes of the judgement of an objective.
const (
	Met      = "met"
	Missed   = "missed"
	Unjudged = "unknown"
)

// Judgement is one judgement of an objective: met, missed or unknown (nothing to judge it by), with the number it was judged by.
type Judgement struct {
	KG        string    `json:"kg"`
	Objective string    `json:"objective_id"`
	At        time.Time `json:"at"`
	Outcome   string    `json:"outcome"`
	Observed  float64   `json:"observed"`
}

// SignalQuery picks signals. Empty fields match everything; Newest orders the newest first (and the limit keeps the newest).
type SignalQuery struct {
	KG      string
	Kind    string
	ID      string
	Metrics []string
	Detail  string
	Window  string
	Run     int64
	Since   time.Time
	Until   time.Time
	// Seq picks the points measured at this change number.
	Seq    int64
	Newest bool
	Limit  int
}

// MaxSignals is the most signals one read gives.
const MaxSignals = 5000

// Store keeps the rows of the observability. The memory store of this unit and the PostgreSQL adapter (migration 0023) implement it and the same tests run
// on both. Appending a signal that has the key of one that is there replaces it, so a run told twice leaves one set of signals.
type Store interface {
	AppendSignals(ctx context.Context, signals []Signal) error
	Signals(ctx context.Context, q SignalQuery) ([]Signal, error)
	// LatestSignals gives, for the metric about the kind of resource in the window, the newest signal of every resource and detail.
	LatestSignals(ctx context.Context, kg, metric, kind, window string) ([]Signal, error)
	// ReplaceHealth makes the rows the health of the KG, drops the rows of resources that are not in it, and gives the transitions it made.
	ReplaceHealth(ctx context.Context, kg string, rows []Health, at time.Time) ([]Transition, error)
	Health(ctx context.Context, kg string) ([]Health, error)
	Transitions(ctx context.Context, kg string, after int64, limit int) ([]Transition, error)
	AppendJudgements(ctx context.Context, rows []Judgement) error
	Judgements(ctx context.Context, kg, objective string, since time.Time) ([]Judgement, error)
}

// signalKey is the key of a signal.
type signalKey struct {
	kg, kind, id, detail, metric, window string
	at                                   int64
	run                                  int64
}

func keyOf(s Signal) signalKey {
	return signalKey{s.KG, s.Kind, s.ID, s.Detail, s.Metric, s.Window, s.At.UnixNano(), s.Run}
}

// Mem is the memory store.
type Mem struct {
	mu          sync.Mutex
	signals     map[signalKey]Signal
	health      map[string]map[[2]string]Health
	transitions []Transition
	seq         int64
	judgements  []Judgement
}

// NewMem makes an empty memory store.
func NewMem() *Mem {
	return &Mem{signals: map[signalKey]Signal{}, health: map[string]map[[2]string]Health{}}
}

var _ Store = (*Mem)(nil)

// AppendSignals implements Store.
func (m *Mem) AppendSignals(_ context.Context, signals []Signal) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range signals {
		if err := s.Validate(); err != nil {
			return err
		}
		s.At = s.At.UTC().Truncate(time.Microsecond)
		m.signals[keyOf(s)] = s
	}
	return nil
}

func (q SignalQuery) matches(s Signal) bool {
	return q.matchesResource(s) && q.matchesWindow(s) && q.matchesTime(s)
}

func (q SignalQuery) matchesResource(s Signal) bool {
	if q.KG != "" && s.KG != q.KG || q.Kind != "" && s.Kind != q.Kind {
		return false
	}
	return (q.ID == "" || s.ID == q.ID) && (q.Detail == "" || s.Detail == q.Detail)
}

func (q SignalQuery) matchesWindow(s Signal) bool {
	if q.Window != "" && s.Window != q.Window || q.Run != 0 && s.Run != q.Run || q.Seq != 0 && s.Seq != q.Seq {
		return false
	}
	return len(q.Metrics) == 0 || contains(q.Metrics, s.Metric)
}

func (q SignalQuery) matchesTime(s Signal) bool {
	if !q.Since.IsZero() && s.At.Before(q.Since.Truncate(time.Microsecond)) {
		return false
	}
	return q.Until.IsZero() || !s.At.After(q.Until.Truncate(time.Microsecond))
}

// SortSignals orders signals by time, then by the key, or the newest first.
func SortSignals(list []Signal, newest bool) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At) != newest
		}
		if a.Run != b.Run {
			return a.Run < b.Run != newest
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		if a.Metric != b.Metric {
			return a.Metric < b.Metric
		}
		return a.Detail < b.Detail
	})
}

// Signals implements Store.
func (m *Mem) Signals(_ context.Context, q SignalQuery) ([]Signal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Signal
	for _, s := range m.signals {
		if q.matches(s) {
			out = append(out, s)
		}
	}
	SortSignals(out, q.Newest)
	limit := q.Limit
	if limit < 1 || limit > MaxSignals {
		limit = MaxSignals
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// LatestSignals implements Store.
func (m *Mem) LatestSignals(_ context.Context, kg, metric, kind, window string) ([]Signal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	best := map[[2]string]Signal{}
	for _, s := range m.signals {
		if s.KG != kg || s.Metric != metric || s.Kind != kind || window != "" && s.Window != window {
			continue
		}
		k := [2]string{s.ID, s.Detail}
		if cur, ok := best[k]; !ok || s.At.After(cur.At) || s.At.Equal(cur.At) && s.Run > cur.Run {
			best[k] = s
		}
	}
	out := make([]Signal, 0, len(best))
	for _, s := range best {
		out = append(out, s)
	}
	SortSignals(out, false)
	return out, nil
}

// Reconcile is what ReplaceHealth does to the rows of a KG, as a pure function the adapters share: the rows with their Since and evaluation time, and the
// transitions of the states that changed (without the Seq the store gives). A resource that is new and not in a bad state is no transition.
func Reconcile(prev, rows []Health, kg string, at time.Time) ([]Health, []Transition) {
	at = at.UTC().Truncate(time.Microsecond)
	old := make(map[[2]string]Health, len(prev))
	for _, r := range prev {
		old[[2]string{r.Kind, r.ID}] = r
	}
	out := make([]Health, 0, len(rows))
	var made []Transition
	for _, r := range rows {
		r.KG, r.Evaluated = kg, at
		p, had := old[[2]string{r.Kind, r.ID}]
		if had && p.State == r.State {
			r.Since = p.Since
		} else {
			r.Since = at
			switch {
			case had:
				made = append(made, Transition{KG: kg, Kind: r.Kind, ID: r.ID, From: p.State, To: r.State, At: at, Causes: r.Causes})
			case Bad(r.State) || r.State == AffectedUpstream:
				made = append(made, Transition{KG: kg, Kind: r.Kind, ID: r.ID, From: "", To: r.State, At: at, Causes: r.Causes})
			}
		}
		out = append(out, r)
	}
	SortTransitions(made)
	return out, made
}

// ReplaceHealth implements Store.
func (m *Mem) ReplaceHealth(_ context.Context, kg string, rows []Health, at time.Time) ([]Transition, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	prev := make([]Health, 0, len(m.health[kg]))
	for _, r := range m.health[kg] {
		prev = append(prev, r)
	}
	next, made := Reconcile(prev, rows, kg, at)
	m.health[kg] = make(map[[2]string]Health, len(next))
	for _, r := range next {
		m.health[kg][[2]string{r.Kind, r.ID}] = r
	}
	for i := range made {
		m.seq++
		made[i].Seq = m.seq
		m.transitions = append(m.transitions, made[i])
	}
	return made, nil
}

// SortTransitions orders the transitions of one evaluation by resource.
func SortTransitions(list []Transition) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Kind != list[j].Kind {
			return list[i].Kind < list[j].Kind
		}
		return list[i].ID < list[j].ID
	})
}

// Health implements Store.
func (m *Mem) Health(_ context.Context, kg string) ([]Health, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Health, 0, len(m.health[kg]))
	for _, r := range m.health[kg] {
		out = append(out, r)
	}
	SortHealth(out)
	return out, nil
}

// SortHealth orders the rows by kind and id.
func SortHealth(list []Health) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Kind != list[j].Kind {
			return list[i].Kind < list[j].Kind
		}
		return list[i].ID < list[j].ID
	})
}

// Transitions implements Store.
func (m *Mem) Transitions(_ context.Context, kg string, after int64, limit int) ([]Transition, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit < 1 {
		limit = 1000
	}
	var out []Transition
	for _, t := range m.transitions {
		if t.Seq > after && (kg == "" || t.KG == kg) {
			out = append(out, t)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

// AppendJudgements implements Store.
func (m *Mem) AppendJudgements(_ context.Context, rows []Judgement) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range rows {
		j.At = j.At.UTC().Truncate(time.Microsecond)
		i := slices.IndexFunc(m.judgements, func(x Judgement) bool { return x.KG == j.KG && x.Objective == j.Objective && x.At.Equal(j.At) })
		if i >= 0 {
			m.judgements[i] = j
		} else {
			m.judgements = append(m.judgements, j)
		}
	}
	return nil
}

// Judgements implements Store.
func (m *Mem) Judgements(_ context.Context, kg, objective string, since time.Time) ([]Judgement, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Judgement
	for _, j := range m.judgements {
		if j.KG == kg && (objective == "" || j.Objective == objective) && !j.At.Before(since.Truncate(time.Microsecond)) {
			out = append(out, j)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}
