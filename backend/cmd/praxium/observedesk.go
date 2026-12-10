package main

import (
	"bytes"
	"context"
	"log/slog"
	"math"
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
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgobserve"
)

// The observability of the server (ADR-0203): the signals of a run are made from the record the service of the runs tells (ingestsvc.Config.Changed), the
// health and the objectives are judged again after a run and every observeEvery, and the quality of the KG is measured when its head has moved. The rows are
// kept in PostgreSQL on a server that has it and in memory on the others (the memory and file stores keep nothing across a restart, as they keep no run
// record either).

// observeEvery is how often the health of every KG is judged again without a run to prompt it: the lateness of a source (freshness) grows with time alone.
// An assumption (defaults.md): a minute is more than the freshness needs and less than the cost of reading the lineage warrants.
const observeEvery = 5 * time.Minute

// The time the two jobs of the worker may take (ADR-0219). The health of a KG is read from the signals and the lineage and is quick, so a minute is more than
// it needs; it never waits for the quality. The quality of a KG is counted by the database over the rows of the KG and takes as long as the KG is big, so it
// has a budget of its own, and a KG that goes over it is left (the health goes on with the quality it had). Both are assumptions to be measured (defaults.md).
const (
	healthBudget  = time.Minute
	qualityBudget = 30 * time.Minute
	// qualityGap is the least time between the end of one measure of a KG and the start of the next: a KG that is written all day is measured as often as it is
	// judged, and not once for each run that ends.
	qualityGap = observeEvery
	// maxQualityWorkers is the most KGs measured at once, however large the pool of reads is.
	maxQualityWorkers = 4
	// keepEvery is how often what is older than its retention, and what belongs to no KG, is forgotten; the first time is keepFirst after the start. keepBudget is
	// the time one round may take (a round that does not end goes on at the next).
	keepEvery  = time.Hour
	keepFirst  = time.Minute
	keepBudget = 30 * time.Minute
)

// observeDesk is the observability the server runs: the service, and the two workers that judge the health and measure the quality.
type observeDesk struct {
	svc   *observe.Service
	kgs   graph.Store
	log   *slog.Logger
	base  context.Context
	clock kernel.Clock
	// kick tells the worker which KG to judge now; a KG that is told twice before the worker comes is judged once.
	mu      sync.Mutex
	pending map[string]bool
	wake    chan struct{}
	every   time.Duration
	done    chan struct{}
	// runs is the record of runs the server reads to make the signals of the runs it did not drive (catchUp); nil where there is none to share (memory). madeRuns are
	// the runs whose signals were made, with the stage they were in, and runFloor the number under which every run is over and made.
	runs     runBook
	registry func() *model.Registry
	madeRuns map[int64]ingest.RunStage
	runFloor int64
	// The quality has its own worker: the KGs it is asked to measure, when each was measured last, and how many it measures at once (the reads of the store keep
	// one connection of their pool for the whole of a measure, so it leaves one to the readers: ADR-0212).
	qmu      sync.Mutex
	qpending map[string]bool
	qlast    map[string]time.Time
	qwake    chan struct{}
	qdone    chan struct{}
	qworkers int
	// The worker that forgets (ADR-0219): the KGs that were deleted and are to be forgotten now, and what it forgets with.
	fmu     sync.Mutex
	forget  map[string]bool
	fwake   chan struct{}
	fdone   chan struct{}
	keep    observe.Retention
	keepers keepers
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
	o := &observeDesk{svc: observe.New(cfg), kgs: on.store, log: on.log, base: ctx, clock: d.clock, pending: map[string]bool{}, wake: make(chan struct{}, 1), every: observeEvery,
		done: make(chan struct{}), qpending: map[string]bool{}, qlast: map[string]time.Time{}, qwake: make(chan struct{}, 1), qdone: make(chan struct{}),
		qworkers: qualityWorkers(d.pools.sizeFor(partStore, flagSize(p.opts.storeWriteConns, p.opts.storeReadConns, p.opts.storeQueryConns)).read), alerts: alerts,
		forget: map[string]bool{}, fwake: make(chan struct{}, 1), fdone: make(chan struct{}), keep: observe.DefaultRetention, keepers: alerts.keepersWith(st)}
	if pool != nil {
		o.runs, o.registry = pgingest.New(pool), func() *model.Registry { return servedRegistry(on) }
	}
	if h, ok := on.store.(interface{ AfterDelete(func(graph.KGID)) }); ok {
		h.AfterDelete(func(kg graph.KGID) { o.forgetSoon(kg.String()) })
	}
	stop := make(chan struct{})
	go o.work(stop)
	go o.workQuality(stop)
	go o.workKeep(stop)
	return o, func() {
		close(stop)
		<-o.done
		<-o.qdone
		<-o.fdone
		alerts.stop()
		closePool()
	}, nil
}

// qualityWorkers is how many KGs are measured at once: the measure of a KG keeps one connection of the read pool of the store of the KGs for as long as it
// takes, so one connection is left to the readers of the server, and a KG is measured by one connection (the connections of the budget are the limit, ADR-0212).
func qualityWorkers(readConns int) int {
	return max(1, min(maxQualityWorkers, readConns-1))
}

// changed is ingestsvc.Config.Changed for the signals: it keeps the signals of the run and has the KG judged again. It never fails the run: a signal that
// cannot be kept is said in the log.
func (o *observeDesk) changed(c ingestsvc.RunChange) {
	if c.End.Stage == "" && c.Left != ingest.LeftAwaiting { // a run that is not at an end and waits for nobody says nothing
		return
	}
	f := observe.RunFacts{Run: c.Run, KG: c.KG.String(), Source: c.Source, Stage: c.End.Stage, Left: c.Left, Class: c.End.Class, Code: c.End.Code,
		Started: c.Started, Ended: c.Ended, Set: c.Set, Report: c.Report, Guard: c.Guard, Times: c.Times}
	ctx, cancel := context.WithTimeout(o.base, 10*time.Second)
	defer cancel()
	if err := o.svc.Record(ctx, f); err != nil {
		o.log.Warn("the signals of a run could not be kept", slog.Int64("run", c.Run), slog.String("error", err.Error()))
		return
	}
	stage := c.End.Stage
	if stage == "" {
		stage = ingest.RunAwaitingConfirmation
	}
	o.told(c.Run, stage)
	o.judgeSoon(c.KG.String())
}

// judgeSoon asks the workers to judge the health of a KG and to measure its quality.
func (o *observeDesk) judgeSoon(kg string) {
	o.mu.Lock()
	o.pending[kg] = true
	o.mu.Unlock()
	nudge(o.wake)
	o.askQuality(kg)
}

// askQuality asks the worker of the quality to measure a KG.
func (o *observeDesk) askQuality(kg string) {
	o.qmu.Lock()
	if o.qpending == nil {
		o.qpending = map[string]bool{}
	}
	o.qpending[kg] = true
	o.qmu.Unlock()
	nudge(o.qwake)
}

func nudge(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// budget is the context of one job: it ends after the time the job may take, and when the worker is stopped.
func (o *observeDesk) budget(stop <-chan struct{}, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(o.base, d)
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// work judges the health of the KGs that were asked for, and of every KG each observeEvery. It does nothing else: the health is what the alerts read, so it
// does not wait for a measure of the quality (ADR-0219). The KGs are judged one after the other, each by the budget of its own, because the transitions that
// the alerts read from a cursor are numbered as they are written, and two judgements that write at once could be read out of their order (ADR-0216).
func (o *observeDesk) work(stop <-chan struct{}) {
	defer close(o.done)
	tick := time.NewTicker(o.every)
	defer tick.Stop()
	o.catchUpRuns(stop)
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			o.catchUpRuns(stop)
			o.judgeAll(stop)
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
				o.judgeHealth(stop, kg)
			}
		}
	}
}

// catchUpRuns makes the signals of the runs the server did not drive (observecatchup.go), by the budget of a judgement of the health.
func (o *observeDesk) catchUpRuns(stop <-chan struct{}) {
	if o.runs == nil {
		return
	}
	ctx, cancel := o.budget(stop, healthBudget)
	defer cancel()
	o.catchUp(ctx, o.registry)
}

// judgeAll judges the health of every KG, and asks for the quality of each.
func (o *observeDesk) judgeAll(stop <-chan struct{}) {
	ctx, cancel := o.budget(stop, healthBudget)
	kgs, err := o.kgs.ListKGs(ctx)
	cancel()
	if err != nil {
		o.log.Warn("the KGs could not be listed to judge their health", slog.String("error", err.Error()))
		return
	}
	for _, kg := range kgs {
		select {
		case <-stop:
			return
		default:
		}
		o.judgeHealth(stop, kg.ID.String())
		o.askQuality(kg.ID.String())
	}
}

// judgeHealth judges the health and the objectives of a KG by the signals it has. A part that the server cannot do (no definitions) is not an error.
func (o *observeDesk) judgeHealth(stop <-chan struct{}, kg string) {
	if !o.svc.CanEvaluate() {
		return
	}
	ctx, cancel := o.budget(stop, healthBudget)
	defer cancel()
	if _, err := o.svc.Evaluate(ctx, kg); err != nil && kernel.CodeOf(err) != kernel.CodeNotFound {
		o.log.Warn("the health of a KG could not be judged", slog.String("kg", kg), slog.String("error", err.Error()))
	}
}

// workQuality measures the quality of the KGs that were asked for, up to qworkers at once. The measure of a big KG takes long; it holds back nothing but the
// measures of the KGs after it.
func (o *observeDesk) workQuality(stop <-chan struct{}) {
	defer close(o.qdone)
	for {
		select {
		case <-stop:
			return
		case <-o.qwake:
		}
		o.qmu.Lock()
		list := make([]string, 0, len(o.qpending))
		for kg := range o.qpending {
			list = append(list, kg)
		}
		o.qpending = map[string]bool{}
		o.qmu.Unlock()
		sort.Strings(list)
		var wg sync.WaitGroup
		slots := make(chan struct{}, max(1, o.qworkers))
		for _, kg := range list {
			select {
			case <-stop:
				wg.Wait()
				return
			case slots <- struct{}{}:
			}
			wg.Add(1)
			go func() {
				defer func() { <-slots; wg.Done() }()
				o.measure(stop, kg)
			}()
		}
		wg.Wait()
	}
}

// measure measures the quality of a KG when its head has moved since the last measure and the last measure is not too near. A KG that is not measured in the
// time of the budget is said in the log and measured again at the next round.
func (o *observeDesk) measure(stop <-chan struct{}, kg string) {
	if !o.svc.CanMeasure() {
		return
	}
	now := o.now()
	o.qmu.Lock()
	last, seen := o.qlast[kg]
	o.qmu.Unlock()
	if seen && now.Sub(last) < qualityGap {
		return
	}
	ctx, cancel := o.budget(stop, qualityBudget)
	defer cancel()
	points, err := o.svc.MeasureQuality(ctx, kg, false)
	o.qmu.Lock()
	if o.qlast == nil {
		o.qlast = map[string]time.Time{}
	}
	o.qlast[kg] = o.now()
	o.qmu.Unlock()
	if err != nil && kernel.CodeOf(err) != kernel.CodeNotFound {
		o.log.Warn("the quality of a KG could not be measured", slog.String("kg", kg), slog.String("error", err.Error()))
		return
	}
	if len(points) > 0 { // the objectives of the fill of an attribute are judged by these points
		o.mu.Lock()
		o.pending[kg] = true
		o.mu.Unlock()
		nudge(o.wake)
	}
}

func (o *observeDesk) now() time.Time {
	if o.clock == nil {
		return time.Time{}
	}
	return o.clock.Now()
}

// keepers are what forgets the rows of the observability and of the alerts: the stores that can (observe.Keeper, alert.Keeper), and where the alerts have got to in
// the transitions of the health (the transitions after it are not forgotten).
type keepers struct {
	obs    observe.Keeper
	alerts alert.Keeper
	cursor func(ctx context.Context) (int64, bool, error)
}

// forgetSoon asks the worker to forget the rows of a KG that was deleted.
func (o *observeDesk) forgetSoon(kg string) {
	o.fmu.Lock()
	if o.forget == nil {
		o.forget = map[string]bool{}
	}
	o.forget[kg] = true
	o.fmu.Unlock()
	nudge(o.fwake)
}

// workKeep forgets what has to go (ADR-0219): the rows of the KGs that are asked for as they are deleted, and every keepEvery the rows of any KG that is not
// in the list (a delete that the server did not see, or that came while it was down) and the rows older than their retention.
func (o *observeDesk) workKeep(stop <-chan struct{}) {
	defer close(o.fdone)
	first := time.NewTimer(keepFirst)
	defer first.Stop()
	tick := time.NewTicker(keepEvery)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-first.C:
			o.sweep(stop)
		case <-tick.C:
			o.sweep(stop)
		case <-o.fwake:
			o.fmu.Lock()
			list := make([]string, 0, len(o.forget))
			for kg := range o.forget {
				list = append(list, kg)
			}
			o.forget = map[string]bool{}
			o.fmu.Unlock()
			sort.Strings(list)
			ctx, cancel := o.budget(stop, keepBudget)
			for _, kg := range list {
				o.forgetKG(ctx, kg)
			}
			cancel()
		}
	}
}

// forgetKG forgets the rows of one KG in the observability and in the alerts, and says in the log what it did not.
func (o *observeDesk) forgetKG(ctx context.Context, kg string) {
	if k := o.keepers.obs; k != nil {
		if _, err := k.ForgetKG(ctx, kg); err != nil {
			o.log.Warn("the rows of the observability of a KG that is gone could not be forgotten", slog.String("kg", kg), slog.String("error", err.Error()))
		}
	}
	if k := o.keepers.alerts; k != nil {
		if _, err := k.ForgetKG(ctx, kg); err != nil {
			o.log.Warn("the alerts of a KG that is gone could not be forgotten", slog.String("kg", kg), slog.String("error", err.Error()))
		}
	}
}

// sweep forgets the rows of every KG that is not in the list, and then the rows that are older than the retention.
func (o *observeDesk) sweep(stop <-chan struct{}) {
	ctx, cancel := o.budget(stop, keepBudget)
	defer cancel()
	// The ids the stores hold are read before the list of KGs, so that a KG that is made between the two is in the list and is not taken for gone.
	var kept []string
	for _, f := range []func(context.Context) ([]string, error){o.keepersObsKGs, o.keepersAlertKGs} {
		got, err := f(ctx)
		if err != nil {
			o.log.Warn("the KGs that the observability holds rows of could not be listed", slog.String("error", err.Error()))
			return
		}
		kept = append(kept, got...)
	}
	kgs, err := o.kgs.ListKGs(ctx)
	if err != nil {
		o.log.Warn("the KGs could not be listed to forget what belongs to none", slog.String("error", err.Error()))
		return
	}
	live := make(map[string]bool, len(kgs))
	for _, kg := range kgs {
		live[kg.ID.String()] = true
	}
	done := map[string]bool{}
	for _, kg := range kept {
		if !live[kg] && !done[kg] {
			done[kg] = true
			o.forgetKG(ctx, kg)
		}
	}
	o.prune(ctx)
}

func (o *observeDesk) keepersObsKGs(ctx context.Context) ([]string, error) {
	if o.keepers.obs == nil {
		return nil, nil
	}
	return o.keepers.obs.KGsKept(ctx)
}

func (o *observeDesk) keepersAlertKGs(ctx context.Context) ([]string, error) {
	if o.keepers.alerts == nil {
		return nil, nil
	}
	return o.keepers.alerts.KGsKept(ctx)
}

// prune forgets the rows that are older than the retention, a call after another while the stores say that there are more.
func (o *observeDesk) prune(ctx context.Context) {
	now := o.now()
	if k := o.keepers.obs; k != nil {
		through := int64(math.MaxInt64) // the alerts that never ran have nothing to read
		if o.keepers.cursor != nil {
			if seq, have, err := o.keepers.cursor(ctx); err != nil {
				o.log.Warn("the cursor of the alerts could not be read, and the transitions are not forgotten", slog.String("error", err.Error()))
				through = 0
			} else if have {
				through = seq
			}
		}
		for {
			n, more, err := k.Prune(ctx, now, o.keep, through)
			if err != nil {
				o.log.Warn("the rows of the observability that are old could not be forgotten", slog.String("error", err.Error()))
				break
			}
			if o.log != nil && n > 0 {
				o.log.Info("praxium forgot rows of the observability that are older than their retention", slog.Int64("rows", n))
			}
			if !more {
				break
			}
		}
	}
	if k := o.keepers.alerts; k != nil {
		for {
			n, more, err := k.Prune(ctx, now.Add(-alert.DefaultKeepResolved))
			if err != nil {
				o.log.Warn("the alerts that were resolved long ago could not be forgotten", slog.String("error", err.Error()))
				break
			}
			if n > 0 {
				o.log.Info("praxium forgot alerts that were resolved long ago", slog.Int64("issues", n))
			}
			if !more {
				break
			}
		}
	}
}
