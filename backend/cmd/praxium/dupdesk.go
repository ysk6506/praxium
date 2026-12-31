package main

import (
	"context"
	"encoding/hex"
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
	// repeats bounds how often the job computes one range again
	repeats duplicates.Repeats
	*pgduplicates.Store
	pool   *pgconn.Pool
	kgs    graph.Store
	reader interface {
		graph.Reader
		graph.Feed
	}
	reg func() *model.Registry
	// head is what the job that applies the decisions reads of the definitions; nil without a data folder, and the job does not run.
	head *dupHead
	// newWriter makes the writer of a KG over its key provider; keysFor is set by the service of the runs (setKeys), without which the job writes nothing.
	newWriter func(graph.KeyProvider) (*graph.Applier, error)
	keysFor   func(context.Context, graph.KGID) (graph.KeyProvider, error)
	// values makes the values of the objects of a split from their records by the rule of the runs (setValues); nil without the service of the runs.
	values duplicates.ValueComputer
	// representatives reads the representative records of objects (setRepresentatives); nil without the service of the runs.
	representatives func(context.Context, graph.KGID, []string, int) (map[string][]ingest.ExceptionRecord, error)
	// recompute runs the run that computes again what a merge or a split touched (setRecompute); nil without the service of the runs.
	recompute func(context.Context, graph.KGID) (bool, error)
	log       *slog.Logger
	base      context.Context
	clock     kernel.Clock
	every     time.Duration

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
		toApply: map[string]graph.KGID{}, applyWake: make(chan struct{}, 1)}
	stop := make(chan struct{})
	if dir != "" {
		o.head = &dupHead{dir: dir, d: deps{clock: d.clock, ids: d.ids}, reg: o.reg}
		o.newWriter = func(keys graph.KeyProvider) (*graph.Applier, error) {
			return graph.NewApplier(on.store, o.reg(), keys, d.clock, d.ids, graph.Options{Semantic: ingestsvc.Semantic})
		}
	}
	var once sync.Once
	o.begin = func() { once.Do(func() { go o.work(stop) }) }
	return o, func() {
		close(stop)
		once.Do(func() { close(o.done) }) // the worker that was never started
		<-o.done
	}
}

// start starts the worker. The server calls it when the service of the runs is there: what a decision is applied with (setKeys, setValues) comes from that service, and a pass
// made before it left the decisions, and the merges of an earlier release, unapplied without a word (ADR-0265 decision 5).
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
	s := &duplicates.Scanner{Reg: o.reg(), Reader: o.reader, Feed: o.reader, Index: pgduplicates.NewIndex(o.pool, kg, o.reg), Store: o.Store, Opts: duplicates.DefaultOptions(), Clock: o.clock, Keys: o.keysOf()}
	end := o.clock.Now().Add(dupRound)
	for _, step := range []func(context.Context) (bool, error){
		func(ctx context.Context) (bool, error) { res, err := s.Pass(ctx, kg); return res.More, err },
		func(ctx context.Context) (bool, error) { _, did, err := s.Rescan(ctx, kg); return did, err },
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

// scope is ingest.DecisionScope: what a run of the KG does for the ranges of the decisions that are not computed again yet (ADR-0265). It does not fail the run: a range
// that cannot be taken or written as done stays for another run, and the failure is said in the log.
func (o *dupDesk) scope(ctx context.Context, kg graph.KGID, set int64) (func(context.Context) error, error) {
	if o == nil {
		return nil, nil
	}
	rec, err := o.reconciler(ctx, kg)
	var settle func(context.Context) error
	if err == nil && rec != nil {
		settle, err = rec.Scope(ctx, kg, set)
	}
	if err != nil {
		o.left(kg, err)
	}
	if settle == nil {
		return nil, nil
	}
	return func(ctx context.Context) error {
		if err := settle(ctx); err != nil {
			o.left(kg, err)
		}
		return nil
	}, nil
}

// reconciler puts the decisions of one KG in line with it; nil when the server has no definitions or does not ingest from sources.
func (o *dupDesk) reconciler(ctx context.Context, kg graph.KGID) (*duplicates.Reconciler, error) {
	keysFor := o.keysOf()
	if o.head == nil || keysFor == nil {
		return nil, nil
	}
	keys, err := keysFor(ctx, kg)
	if err != nil {
		return nil, err
	}
	writer, err := o.newWriter(keys)
	if err != nil {
		return nil, err
	}
	return &duplicates.Reconciler{Recompute: o.recomputeOf(), Repeats: &o.repeats, Reg: o.reg, Reader: o.reader, Writer: writer, Decisions: o.head, Ledger: o.Store, Cands: o.Store, Placer: o.head.Placer, Clock: o.clock, KeyHash: dupKeyHash, Values: o.valuesOf(),
		Audit: func(event string, attrs ...any) {
			o.log.Info("audit", append([]any{"audit", true, "event", event, "actor", "system", "actor_kind", "system"}, attrs...)...)
		}}, nil
}

// applyDecisions is the job dupapply for one KG (ADR-0242 decision 4): the decisions of the definitions are put in line with the KG. It runs beside the scan: a candidate the
// scan keeps after its pair was decided keeps the decided state.
func (o *dupDesk) applyDecisions(ctx context.Context, kg graph.KGID) {
	rec, err := o.reconciler(ctx, kg)
	if err != nil {
		o.fail(kg, err)
		return
	}
	if rec == nil {
		o.log.Debug("the decisions about duplicates are not applied: the server has no definitions or does not ingest from sources", slog.String("kg", kg.String()))
		return
	}
	sum, err := rec.Pass(ctx, kg)
	if err != nil {
		o.fail(kg, err)
		return
	}
	if sum.Merged+sum.Split+sum.Waiting+sum.Refused+sum.Contradicted+sum.Recontexted+sum.Collided+sum.Recomputed > 0 {
		o.log.Info("the decisions about duplicates were applied", slog.String("kg", kg.String()), slog.Int("merged", sum.Merged), slog.Int("split", sum.Split),
			slog.Int("waiting_for_lease", sum.Waiting), slog.Int("refused", sum.Refused), slog.Int("contradicted", sum.Contradicted),
			slog.Int("child_lines_made", sum.Recontexted), slog.Int("child_pairs_merged", sum.Collided), slog.Int("decisions_computed_again", sum.Recomputed))
	}
	if sum.Waiting > 0 {
		time.AfterFunc(time.Minute, func() { o.scanSoon(kg) }) // an ingest run holds the lease: look again soon
	}
}

// setRecompute is given by the service of the runs: a merge and a split end with a run that computes their range again from the records (ADR-0265).
func (o *dupDesk) setRecompute(f func(context.Context, graph.KGID) (bool, error)) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.recompute = f
}

func (o *dupDesk) recomputeOf() func(context.Context, graph.KGID) (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.recompute
}

// setKeys is given by the service of the runs, which owns the hash key of the installation (ADR-0244): a merge writes content hashes, and they are the KG's own.
func (o *dupDesk) setKeys(f func(context.Context, graph.KGID) (graph.KeyProvider, error)) {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.keysFor = f
	o.mu.Unlock()
}

// setValues is given by the service of the runs, which owns the plans of the sources: a split makes the values of its two objects by the rule a run makes them by.
func (o *dupDesk) setValues(f func(ctx context.Context, kg graph.KGID, under []string, groups []ingest.ValueGroup) ([]ingest.GroupValues, error)) {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.values = func(ctx context.Context, kg graph.KGID, under []string, groups []duplicates.ValueGroup) ([]duplicates.GroupValues, error) {
		asked := make([]ingest.ValueGroup, len(groups))
		for i, g := range groups {
			asked[i] = ingest.ValueGroup{Object: g.Object.String(), Take: g.Take}
		}
		got, err := f(ctx, kg, under, asked)
		if err != nil {
			return nil, err
		}
		out := make([]duplicates.GroupValues, 0, len(got))
		for i, v := range got {
			out = append(out, duplicates.GroupValues{Object: groups[i].Object, Lines: v.Lines, Retirable: v.Retirable, Made: v.Made, Name: v.Name, Attrs: v.Attrs, SourceRefs: v.SourceRefs, MinGrade: v.MinGrade})
		}
		return out, nil
	}
	o.mu.Unlock()
}

func (o *dupDesk) valuesOf() duplicates.ValueComputer {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.values
}

func (o *dupDesk) keysOf() func(context.Context, graph.KGID) (graph.KeyProvider, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.keysFor
}

// definitionsMerged is told that the head of the definitions moved: the decisions of every KG are looked at again soon.
func (o *dupDesk) definitionsMerged() {
	if o == nil || o.head == nil {
		return
	}
	ctx, cancel := context.WithTimeout(o.base, time.Minute)
	defer cancel()
	kgs, err := o.kgs.ListKGs(ctx)
	if err != nil {
		return
	}
	for _, kg := range kgs {
		o.scanSoon(kg.ID)
	}
}

func (o *dupDesk) fail(kg graph.KGID, err error) {
	if o.base.Err() != nil || kernel.CodeOf(err) == graph.CodeKGNotFound {
		return
	}
	o.log.Warn("the scan for duplicates of a KG failed and goes on at the next round", slog.String("kg", kg.String()), slog.String("error", err.Error()))
}

// left says in the log that a run could not take or finish the range of a decision: the range stays for another run.
func (o *dupDesk) left(kg graph.KGID, err error) {
	if o.base.Err() == nil {
		o.log.Warn("the range of a decision about duplicates is left for another run", slog.String("kg", kg.String()), slog.String("error", err.Error()))
	}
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

// dupKeyHash is the signature the identification makes of a key, in hexadecimal: what a split tells the key lines of its two sides apart by (ADR-0255 decision 4).
func dupKeyHash(name, value string) (string, bool) {
	h, ok := ingest.ExceptionKeyHash(name, value)
	return hex.EncodeToString(h[:]), ok
}

// ParentMerge implements kgread.DuplicateSplitScout.
func (o *dupDesk) ParentMerge(ctx context.Context, kg graph.KGID, a, b string) (string, error) {
	recs, err := o.Store.Records(ctx, kg)
	if err != nil {
		return "", err
	}
	standing := map[string]duplicates.MergeRecord{}
	for _, rec := range recs {
		if rec.State == duplicates.MergeMerged {
			standing[rec.Absorbed] = rec
		}
	}
	for _, rec := range standing {
		if _, ok := standing[rec.Cause]; ok && duplicates.PairKey(rec.Survivor, rec.Absorbed) == duplicates.PairKey(a, b) {
			return rec.Cause, nil
		}
	}
	return "", nil
}

// MergeKeyLines are the key lines of a merge, each with the object the split gives it to (kgread.DuplicateSplitScout): the lines a person gives in the decision of different
// (ADR-0255 decision 4).
func (o *dupDesk) MergeKeyLines(ctx context.Context, kg graph.KGID, retired, into string) ([]duplicates.KeyLine, error) {
	rec := &duplicates.Reconciler{Reg: o.reg, Reader: o.reader, Ledger: o.Store, KeyHash: dupKeyHash}
	return rec.MergeKeyLines(ctx, kg, retired, into)
}
