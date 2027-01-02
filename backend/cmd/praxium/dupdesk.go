package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgduplicates"
)

// The scan for duplicates (ADR-0242 decision 2): a worker that follows the change number of each KG, judges the objects that changed against the objects that share
// a value with them, and keeps the candidates in the tables of PostgreSQL. It wakes at the end of a run and every dupEvery, and one pass takes at most the objects and
// the time of duplicates.DefaultOptions. A server that is not on PostgreSQL has none: the routes of the candidates answer server.unavailable.

// dupEvery is how often every KG is scanned without a run to prompt it: a run that ended while the server was down, a change another server wrote, a rescan that was
// asked. An assumption (defaults.md): five minutes, the same as the health of the KGs.
const dupEvery = 5 * time.Minute

// dupRound is how long one KG is scanned before its turn ends: no pass starts after it, and what is left is asked again, to go on from the watermark. A pass that has begun
// is not cut at it (its work would be lost); each step of the scan has a limit of its own of the same length, for a database that does not answer.
const dupRound = 10 * time.Minute

// dupDesk is the scan the server runs: the store of the candidates and the worker over it.
type dupDesk struct {
	*pgduplicates.Store
	pool   *pgconn.Pool
	kgs    graph.Store
	reader interface {
		graph.Reader
		graph.Feed
	}
	reg func() *model.Registry
	// head is what the job of the decisions reads of the definitions; nil without a data folder, and the job does not run.
	head *dupHead
	// keysFor is set by the service of the runs (setKeys).
	keysFor func(context.Context, graph.KGID) (graph.KeyProvider, error)
	// representatives reads the representative records of objects (setRepresentatives); nil without the service of the runs.
	representatives func(context.Context, graph.KGID, []string, int) (map[string][]ingest.ExceptionRecord, error)
	// recompute runs the run that computes again what changed decisions are about, and collected says whether a KG has anything to compute from (setRecompute); nil
	// without the service of the runs.
	recompute func(context.Context, graph.KGID) (bool, error)
	// upgrade says whether a KG has still to be computed whole after an upgrade (setUpgrade)
	upgrade   func(context.Context, graph.KGID) (bool, error)
	collected func(context.Context, graph.KGID) (bool, error)
	// asked is what the job last asked a run for, and marked the rows it marked as applying, whose audit line waits for their run; both by KG.
	asked  map[string]*dupAsked
	marked map[string]map[[2]string]duplicates.Decision
	log    *slog.Logger
	base   context.Context
	clock  kernel.Clock
	every  time.Duration

	// begin starts the worker (start).
	begin func()

	mu      sync.Mutex
	pending map[string]graph.KGID
	wake    chan struct{}
	done    chan struct{}
	// The decisions are applied in a turn of their own, so that they do not wait behind the scan of a large KG.
	toApply   map[string]graph.KGID
	applyWake chan struct{}
}

// serveDuplicates makes the scan over the pool and the store of the KGs; the worker starts with start. It gives nil for a store that cannot be scanned (not PostgreSQL). The
// function it gives stops the worker; the pool is the caller's.
func serveDuplicates(ctx context.Context, d wiring, on servedStore, pool *pgconn.Pool, dir string) (*dupDesk, func()) {
	reader, ok := on.store.(interface {
		graph.Reader
		graph.Feed
	})
	if pool == nil || !ok {
		return nil, func() {}
	}
	o := &dupDesk{Store: pgduplicates.NewStore(pool), pool: pool, kgs: on.store, reader: reader, reg: func() *model.Registry { return servedRegistry(on) }, log: on.log, base: ctx,
		clock: d.clock, every: dupEvery, pending: map[string]graph.KGID{}, wake: make(chan struct{}, 1), done: make(chan struct{}),
		toApply: map[string]graph.KGID{}, applyWake: make(chan struct{}, 1),
		asked: map[string]*dupAsked{}, marked: map[string]map[[2]string]duplicates.Decision{}}
	stop := make(chan struct{})
	if dir != "" {
		o.head = &dupHead{dir: dir, d: deps{clock: d.clock, ids: d.ids}, reg: o.reg}
	}
	var once sync.Once
	o.begin = func() { once.Do(func() { go o.work(stop) }) }
	return o, func() {
		close(stop)
		once.Do(func() { close(o.done) }) // the worker that was never started
		<-o.done
	}
}

// start starts the worker. The server calls it when the service of the runs is there: what a decision is computed with (setRecompute) comes from that service.
func (o *dupDesk) start() {
	if o != nil {
		o.begin()
	}
}

// service is the candidates the reads use, or nil for a server that has none (never a typed nil in an interface).
func (o *dupDesk) service() kgread.DuplicateBook {
	if o == nil {
		return nil
	}
	return o
}

// AskRescan asks for a type to be scanned again from its first object, and wakes the worker for the KG.
func (o *dupDesk) AskRescan(ctx context.Context, kg graph.KGID, typeID string) error {
	if err := o.Store.AskRescan(ctx, kg, typeID); err != nil {
		return err
	}
	o.scanSoon(kg)
	return nil
}

// changed is ingestsvc.Config.Changed for the scan: a run that ended may have changed the KG, so the KG is scanned soon.
func (o *dupDesk) changed(c ingestsvc.RunChange) {
	if c.End.Stage == "" {
		return
	}
	o.scanSoon(c.KG)
}

// scanSoon asks for a KG to be scanned and its decisions to be applied.
func (o *dupDesk) scanSoon(kg graph.KGID) {
	o.mu.Lock()
	o.pending[kg.String()] = kg
	if o.toApply != nil {
		o.toApply[kg.String()] = kg
	}
	o.mu.Unlock()
	nudge(o.wake)
	nudge(o.applyWake)
}

// taken empties a queue of KGs and gives what was in it.
func (o *dupDesk) taken(queue *map[string]graph.KGID) []graph.KGID {
	o.mu.Lock()
	defer o.mu.Unlock()
	list := make([]graph.KGID, 0, len(*queue))
	for _, kg := range *queue {
		list = append(list, kg)
	}
	*queue = map[string]graph.KGID{}
	return list
}

// work runs the two turns until the server stops: one scans the KGs, one applies the decisions. Each takes the KGs that were asked for and, every dupEvery, every KG; the KGs
// of a turn go one after the other.
func (o *dupDesk) work(stop <-chan struct{}) {
	defer close(o.done)
	var turns sync.WaitGroup
	turns.Add(1)
	go func() {
		defer turns.Done()
		o.turn(stop, o.applyWake, &o.toApply, o.applyKG)
	}()
	o.turn(stop, o.wake, &o.pending, o.scanKG)
	turns.Wait()
}

// turn does one of the two jobs for the KGs.
func (o *dupDesk) turn(stop <-chan struct{}, wake <-chan struct{}, queue *map[string]graph.KGID, job func(<-chan struct{}, graph.KGID)) {
	tick := time.NewTicker(o.every)
	defer tick.Stop()
	o.all(stop, job)
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			o.all(stop, job)
		case <-wake:
			for _, kg := range o.taken(queue) {
				job(stop, kg)
			}
		}
	}
}

// all does a job for every KG.
func (o *dupDesk) all(stop <-chan struct{}, job func(<-chan struct{}, graph.KGID)) {
	ctx, cancel := context.WithTimeout(o.base, time.Minute)
	kgs, err := o.kgs.ListKGs(ctx)
	cancel()
	if err != nil {
		o.log.Warn("the KGs could not be listed for the duplicates", slog.String("error", err.Error()))
		return
	}
	for _, kg := range kgs {
		select {
		case <-stop:
			return
		default:
		}
		job(stop, kg.ID)
	}
}

// whileServing is a context that ends when the server stops, or after limit.
func (o *dupDesk) whileServing(stop <-chan struct{}, limit time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(o.base, limit)
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// applyKG applies the decisions of one KG.
func (o *dupDesk) applyKG(stop <-chan struct{}, kg graph.KGID) {
	ctx, cancel := o.whileServing(stop, dupRound)
	defer cancel()
	o.applyDecisions(ctx, kg)
}

// scanKG runs passes over one KG while there are changes left, then the rescans that were asked, and starts none after dupRound: the KG is asked again for what is left. A
// failure is said in the log and the KG waits for the next round: the watermark is where it was.
func (o *dupDesk) scanKG(stop <-chan struct{}, kg graph.KGID) {
	index := pgduplicates.NewIndex(o.pool, kg, o.reg)
	s := &duplicates.Scanner{Reg: o.reg(), Reader: o.reader, Feed: o.reader, Index: index, Store: o.Store, Opts: duplicates.DefaultOptions(), Clock: o.clock, Keys: o.keysOf()}
	end := o.clock.Now().Add(dupRound)
	for _, step := range []func(context.Context) (bool, error){
		func(ctx context.Context) (bool, error) { res, err := s.Pass(ctx, kg); return res.More, err },
		func(ctx context.Context) (bool, error) { _, did, err := s.Rescan(ctx, kg); return did, err },
		// after the passes, which let a candidate of a dispute go stale when they judge its objects again (ADR-0266 decision 2.4)
		func(ctx context.Context) (bool, error) { return false, s.Disputed(ctx, kg, index) },
	} {
		for more := true; more; {
			ctx, cancel := o.whileServing(stop, dupRound)
			var err error
			more, err = step(ctx)
			stopped := ctx.Err() != nil
			cancel()
			if err != nil {
				o.fail(kg, err)
				return
			}
			if stopped {
				return
			}
			if more && !o.clock.Now().Before(end) {
				o.scanAgain(kg)
				return
			}
		}
	}
}

// scanAgain asks for the scan of a KG to go on in a later turn.
func (o *dupDesk) scanAgain(kg graph.KGID) {
	o.mu.Lock()
	o.pending[kg.String()] = kg
	o.mu.Unlock()
	nudge(o.wake)
}

// setKeys is given by the service of the runs, which owns the hash key of the installation (ADR-0244): the scan reads content hashes, and they are the KG's own.
func (o *dupDesk) setKeys(f func(context.Context, graph.KGID) (graph.KeyProvider, error)) {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.keysFor = f
	o.mu.Unlock()
}

func (o *dupDesk) keysOf() func(context.Context, graph.KGID) (graph.KeyProvider, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.keysFor
}

func (o *dupDesk) fail(kg graph.KGID, err error) {
	if o.base.Err() != nil || kernel.CodeOf(err) == graph.CodeKGNotFound {
		return
	}
	o.log.Warn("the scan for duplicates of a KG failed and goes on at the next round", slog.String("kg", kg.String()), slog.String("error", err.Error()))
}

// IdentityEvents is the identity history of the KG (kgread.IdentityEventBook).
func (o *dupDesk) IdentityEvents(ctx context.Context, kg graph.KGID) ([]graph.IdentityEvent, error) {
	snap, err := o.reader.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadLatest})
	if err != nil {
		return nil, err
	}
	return snap.IdentityEvents(ctx)
}

// StrongKeys are the strong keys the objects hold now (kgread.DuplicateKeyReader): what a decision keeps of the two objects of a pair.
func (o *dupDesk) StrongKeys(ctx context.Context, kg graph.KGID, typeID model.ObjectTypeID, ids ...graph.ObjectID) ([]duplicates.ExceptionKey, error) {
	snap, err := o.reader.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadLatest})
	if err != nil {
		return nil, err
	}
	return duplicates.StrongKeysOf(ctx, o.reg(), snap, typeID, ids...)
}
