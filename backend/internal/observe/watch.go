package observe

import (
	"math"
	"sort"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// A watch over the signals for the events of the metrics that moved (ADR-0224). The server does not push the points of the metrics: a dashboard reads them
// again. What it wants to be told is that a series moved a lot, and only that, so that it does not read all the time and does not read for nothing. A series is
// told when it differs from the value it was last told at by Threshold or more, counted as |new - told| / max(|told|, 1): for a ratio that is the difference,
// for a count the share of it. The first value of a series is only taken as the value it is told at. What moved in a KG is put in one event, and a KG has at
// most one in Every, so that the work of one server is a few events a minute however many runs there are.

// SeriesRef is one series that moved: the metric and the resource it is about.
type SeriesRef struct {
	Metric, Kind, ID string
}

// WatchConfig sets a watch.
type WatchConfig struct {
	// Threshold is the change that makes a series move, as a share (0.2 is a fifth); zero is DefaultMetricsThreshold.
	Threshold float64
	// Every is the least time between two events of one KG; zero is DefaultMetricsEvery.
	Every time.Duration
	// Now is the clock; nil is the system clock. After runs f once after d and gives the way to stop it; nil is time.AfterFunc. Both are for tests.
	Now   func() time.Time
	After func(d time.Duration, f func()) (stop func())
	// Emit is told the series that moved in a KG, at most MaxSeries of them, and whether more moved. It runs on a goroutine of the watch and must be quick.
	Emit func(kg string, series []SeriesRef, truncated bool)
	// MaxSeries is how many series one event names; zero is 100. MaxTold is how many series the watch remembers a value of; when it is full it forgets them all
	// (a series is then taken for a new one, which tells nothing); zero is 100000.
	MaxSeries, MaxTold int
}

// The defaults of a watch.
const (
	DefaultMetricsThreshold = 0.2
	DefaultMetricsEvery     = 15 * time.Second
)

type watchKey struct{ kg, metric, kind, id, detail string }

// Watch remembers the value each series was last told at.
type Watch struct {
	cfg  WatchConfig
	mu   sync.Mutex
	told map[watchKey]float64
	kgs  map[string]*watchKG
}

type watchKG struct {
	pending   map[SeriesRef]bool
	last      time.Time
	scheduled bool
}

// NewWatch makes a watch.
func NewWatch(cfg WatchConfig) *Watch {
	if cfg.Threshold <= 0 {
		cfg.Threshold = DefaultMetricsThreshold
	}
	if cfg.Every <= 0 {
		cfg.Every = DefaultMetricsEvery
	}
	if cfg.Now == nil {
		cfg.Now = kernel.SystemClock{}.Now
	}
	if cfg.After == nil {
		cfg.After = func(d time.Duration, f func()) func() { t := time.AfterFunc(d, f); return func() { t.Stop() } }
	}
	if cfg.MaxSeries <= 0 {
		cfg.MaxSeries = 100
	}
	if cfg.MaxTold <= 0 {
		cfg.MaxTold = 100000
	}
	return &Watch{cfg: cfg, told: map[watchKey]float64{}, kgs: map[string]*watchKG{}}
}

// moved says whether a value differs from the one a series was told at by the threshold or more.
func (w *Watch) moved(told, now float64) bool {
	return math.Abs(now-told)/math.Max(math.Abs(told), 1) >= w.cfg.Threshold
}

// See takes the signals that were kept. A series that moved is put to be told, and told at once when the KG has not had an event in Every, else when that time
// is over.
func (w *Watch) See(signals []Signal) {
	w.mu.Lock()
	defer w.mu.Unlock()
	touched := map[string]bool{}
	for _, sg := range signals {
		k := watchKey{sg.KG, sg.Metric, sg.Kind, sg.ID, sg.Detail}
		told, seen := w.told[k]
		if !seen {
			if len(w.told) >= w.cfg.MaxTold {
				w.told = map[watchKey]float64{}
			}
			w.told[k] = sg.Value
			continue
		}
		if !w.moved(told, sg.Value) {
			continue
		}
		w.told[k] = sg.Value
		st := w.kg(sg.KG)
		st.pending[SeriesRef{Metric: sg.Metric, Kind: sg.Kind, ID: sg.ID}] = true
		touched[sg.KG] = true
	}
	for kg := range touched {
		w.arm(kg)
	}
}

func (w *Watch) kg(kg string) *watchKG {
	st := w.kgs[kg]
	if st == nil {
		st = &watchKG{pending: map[SeriesRef]bool{}}
		w.kgs[kg] = st
	}
	return st
}

// arm has the pending series of a KG told when the time since its last event is over (the caller holds the lock).
func (w *Watch) arm(kg string) {
	st := w.kg(kg)
	if st.scheduled {
		return
	}
	wait := st.last.Add(w.cfg.Every).Sub(w.cfg.Now())
	if wait < 0 {
		wait = 0
	}
	st.scheduled = true
	w.cfg.After(wait, func() { w.Flush(kg) })
}

// Flush tells the series that moved in a KG now.
func (w *Watch) Flush(kg string) {
	w.mu.Lock()
	st := w.kgs[kg]
	if st == nil {
		w.mu.Unlock()
		return
	}
	st.scheduled = false
	if len(st.pending) == 0 {
		w.mu.Unlock()
		return
	}
	series := make([]SeriesRef, 0, len(st.pending))
	for r := range st.pending {
		series = append(series, r)
	}
	st.pending = map[SeriesRef]bool{}
	st.last = w.cfg.Now()
	w.mu.Unlock()
	sort.Slice(series, func(i, j int) bool {
		a, b := series[i], series[j]
		if a.Metric != b.Metric {
			return a.Metric < b.Metric
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.ID < b.ID
	})
	truncated := len(series) > w.cfg.MaxSeries
	if truncated {
		series = series[:w.cfg.MaxSeries]
	}
	if w.cfg.Emit != nil {
		w.cfg.Emit(kg, series, truncated)
	}
}
