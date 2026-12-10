package main

import (
	"bytes"
	"context"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/lineage"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgobserve"
)

// The observability of the server (ADR-0203): the signals of a run are made from the record the service of the runs tells (ingestsvc.Config.Changed), the
// health and the objectives are judged again after a run and every observeEvery, and the quality of the KG is measured when its head has moved. The rows are
// kept in PostgreSQL on a server that has it and in memory on the others (the memory and file stores keep nothing across a restart, as they keep no run
// record either).

// observeEvery is how often the health of every KG is judged again without a run to prompt it: the lateness of a source (freshness) grows with time alone.
// An assumption (defaults.md): a minute is more than the freshness needs and less than the cost of reading the lineage warrants.
const observeEvery = 5 * time.Minute

// observeDesk is the observability the server runs: the service, and the worker that judges.
type observeDesk struct {
	svc  *observe.Service
	kgs  graph.Store
	log  *slog.Logger
	base context.Context
	// kick tells the worker which KG to judge now; a KG that is told twice before the worker comes is judged once.
	mu      sync.Mutex
	pending map[string]bool
	wake    chan struct{}
	every   time.Duration
	done    chan struct{}
	// alerts are the alerts of the server (ADR-0216); they live and stop with the observability, whose transitions they read.
	alerts *alertDesk
}

// service is the observability service, or nil for a server that has none (never a typed nil in an interface or a field that is tested against nil).
func (o *observeDesk) service() *observe.Service {
	if o == nil {
		return nil
	}
	return o.svc
}

// alertDesk is the alerts of the server, or nil for a server that has none.
func (o *observeDesk) alertDesk() *alertDesk {
	if o == nil {
		return nil
	}
	return o.alerts
}

// observeDefs is observe.Definitions over the definition items of the folder of the server.
type observeDefs struct {
	desk  *itemsDesk
	holds func(string) bool
	log   *slog.Logger
}

func (o observeDefs) Lineage(ctx context.Context) (*lineage.Graph, error) { return o.desk.Lineage(ctx) }

// Sources gives the schedule of each source of the head and whether it is stopped on purpose: disabled in its definition, or put on hold.
func (o observeDefs) Sources(ctx context.Context) ([]observe.SourceInfo, error) {
	_, items, err := o.desk.head(ctx)
	if err != nil {
		return nil, err
	}
	var out []observe.SourceInfo
	for _, it := range items {
		if it.Kind != ingest.ItemKindSource {
			continue
		}
		src, err := ingest.ParseAdapterSource(bytes.NewReader(it.Body))
		if err != nil {
			continue
		}
		info := observe.SourceInfo{ID: src.ID, Paused: src.Disabled || o.holds != nil && o.holds(src.ID)}
		if src.Schedule != nil {
			info.Every = src.Schedule.EveryDuration()
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Objectives gives the objectives of the head. One that is not readable is left out and said in the log: the check of a change refuses such a document, so
// it is not there unless the folder was edited by hand.
func (o observeDefs) Objectives(ctx context.Context) ([]observe.Objective, error) {
	_, items, err := o.desk.head(ctx)
	if err != nil {
		return nil, err
	}
	var out []observe.Objective
	for _, it := range items {
		if it.Kind != definitions.KindObjective {
			continue
		}
		obj, problems := observe.ParseObjective(it.Body)
		if len(problems) > 0 {
			if o.log != nil {
				o.log.Warn("an objective of the definitions is not readable and is not judged", slog.String("item", it.ItemID), slog.String("problem", problems[0].Message))
			}
			continue
		}
		out = append(out, obj)
	}
	observe.SortObjectives(out)
	return out, nil
}

// serveObserve makes the observability over the store the server runs on and starts the worker that judges. The function it gives stops the worker and
// closes the pool.
func serveObserve(ctx context.Context, p serverPlan, d wiring, on servedStore) (*observeDesk, func(), error) {
	var st observe.Store = observe.NewMem()
	var pool *pgconn.Pool
	closePool := func() {}
	if p.opts.store == storePostgres {
		var err error
		pool, err = openPool(ctx, p.opts.pgLink(), d, partObserve)
		if err != nil {
			return nil, func() {}, err
		}
		st, closePool = pgobserve.New(pool), func() { closeLogged(pool.Close, on.log) }
	}
	// The alerts read the transitions the evaluation makes (ADR-0216); the evaluation wakes them through the pointer, which is set before the worker starts.
	var waking atomic.Pointer[alert.Service]
	cfg := observe.Config{Store: st, KGs: on.store, Reader: on.store, Registry: func() *model.Registry { return servedRegistry(on) }, Clock: d.clock, Log: on.log}
	cfg.OnTransition = func([]observe.Transition) {
		if a := waking.Load(); a != nil {
			a.Wake()
		}
	}
	var defs *itemsDesk
	if dir := modelFolder(p.opts); dir != "" {
		defs = newItemsDesk(dir, d, on.follow)
		cfg.Defs = observeDefs{desk: defs, holds: on.holdFunc(), log: on.log}
	}
	alerts, err := newAlertDesk(ctx, p, d, on, alertSources{pool: pool, health: st, defs: defs})
	if err != nil {
		closePool()
		return nil, func() {}, err
	}
	waking.Store(alerts.service())
	o := &observeDesk{svc: observe.New(cfg), kgs: on.store, log: on.log, base: ctx, pending: map[string]bool{}, wake: make(chan struct{}, 1), every: observeEvery, done: make(chan struct{}), alerts: alerts}
	stop := make(chan struct{})
	go o.work(stop)
	return o, func() {
		close(stop)
		<-o.done
		alerts.stop()
		closePool()
	}, nil
}

// changed is ingestsvc.Config.Changed for the signals: it keeps the signals of the run and has the KG judged again. It never fails the run: a signal that
// cannot be kept is said in the log.
func (o *observeDesk) changed(c ingestsvc.RunChange) {
	if c.End.Stage == "" && c.Left != ingest.LeftAwaiting { // a run that is not at an end and waits for nobody says nothing
		return
	}
	f := observe.RunFacts{Run: c.Run, KG: c.KG.String(), Source: c.Source, Stage: c.End.Stage, Left: c.Left, Class: c.End.Class, Code: c.End.Code,
		Started: c.Started, Ended: c.Ended, Set: c.Set, Report: c.Report, Guard: c.Guard, Times: c.Times, Stream: c.Stream}
	ctx, cancel := context.WithTimeout(o.base, 10*time.Second)
	defer cancel()
	if err := o.svc.Record(ctx, f); err != nil {
		o.log.Warn("the signals of a run could not be kept", slog.Int64("run", c.Run), slog.String("error", err.Error()))
		return
	}
	o.judgeSoon(c.KG.String())
}

// judgeSoon asks the worker to judge a KG and measure it.
func (o *observeDesk) judgeSoon(kg string) {
	o.mu.Lock()
	o.pending[kg] = true
	o.mu.Unlock()
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// work judges the KGs that were asked for, and every KG each observeEvery.
func (o *observeDesk) work(stop <-chan struct{}) {
	defer close(o.done)
	tick := time.NewTicker(o.every)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			o.judgeAll()
		case <-o.wake:
			o.mu.Lock()
			list := make([]string, 0, len(o.pending))
			for kg := range o.pending {
				list = append(list, kg)
			}
			o.pending = map[string]bool{}
			o.mu.Unlock()
			sort.Strings(list)
			for _, kg := range list {
				o.judge(kg)
			}
		}
	}
}

func (o *observeDesk) judgeAll() {
	ctx, cancel := context.WithTimeout(o.base, time.Minute)
	defer cancel()
	kgs, err := o.kgs.ListKGs(ctx)
	if err != nil {
		o.log.Warn("the KGs could not be listed to judge their health", slog.String("error", err.Error()))
		return
	}
	for _, kg := range kgs {
		o.judge(kg.ID.String())
	}
}

// judge measures the quality of a KG when its head has moved and judges its health and objectives. A part that the server cannot do (no definitions, no
// reader) is not an error.
func (o *observeDesk) judge(kg string) {
	ctx, cancel := context.WithTimeout(o.base, time.Minute)
	defer cancel()
	if o.svc.CanMeasure() {
		if _, err := o.svc.MeasureQuality(ctx, kg, false); err != nil && kernel.CodeOf(err) != kernel.CodeNotFound {
			o.log.Warn("the quality of a KG could not be measured", slog.String("kg", kg), slog.String("error", err.Error()))
		}
	}
	if o.svc.CanEvaluate() {
		if _, err := o.svc.Evaluate(ctx, kg); err != nil && kernel.CodeOf(err) != kernel.CodeNotFound {
			o.log.Warn("the health of a KG could not be judged", slog.String("kg", kg), slog.String("error", err.Error()))
		}
	}
}
