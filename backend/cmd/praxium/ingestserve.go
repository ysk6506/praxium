package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/identity"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
)

// The service of the runs of the sources of a server started with -source-ingestion (ADR-0134): it is made of the kit of the sources
// (ADR-0133), the record of runs on its own pools (openIngestStore) and the store of the KGs, takes over the runs it may in the
// background once the server listens, and is closed before the pools and the store.

// servedStore is what the server opened that the service of the runs and the API server are made over.
type servedStore struct {
	store graph.Store
	reg   *model.Registry
	log   *slog.Logger
	// held is what the server holds of the definitions (ADR-0152); nil serves reg as it is (the tests that make the parts alone).
	held *holder
	// follow is the following of the head of the server, which a run calls before it takes the bundle the server holds (ADR-0156);
	// nil with held nil.
	follow *following
	// events is the log of events the routes of events read and the runs append to (ADR-0184); nil makes none (the tests that make the parts alone).
	events *events.Log
	// graphs is the desk of the graph stores of a PostgreSQL server (ADR-0173); nil for the other stores.
	graphs *graphDesk
	// kgAdmin is the desk of the life of a KG (ADR-0254); nil for a store that is not PostgreSQL.
	kgAdmin *kgDesk
	// queries is the desk of the queries of a PostgreSQL server started with -queries (ADR-0186); nil for the other servers.
	queries *queryDesk
	// records is where the dry run of a proposal reads the stored records from (ADR-0195); the service of the runs fills it when it has the record of runs.
	records *recordsHolder
	// audit is the durable audit record (ADR-0194); nil only in the tests that make a part alone.
	audit access.AuditLog
	// control keeps the lists of the sources on hold and of the queries that are off; holds is the list of the holds over it.
	control identity.Store
	holds   *holdBook
	// jobs are the daily jobs of the audit record; newServer gives them the secrets of the sources.
	jobs *auditJobs
	// kafka is the consumers of the Kafka sources, which the status of a source and the health read; empty where the server reads no source.
	kafka *kafkaHolder
	// trials is where the service of the trial ingests (ADR-0245) is given what the service of the runs has; nil in the tests that make a part alone.
	trials *trialHolder
	// observe is the observability of the data (ADR-0203): the signals of the runs, the health, the quality and the objectives; nil only in the tests that make a part alone.
	observe *observeDesk
	// dups is the scan for duplicates (ADR-0242) and the candidates it keeps; nil for a store that is not PostgreSQL.
	dups *dupDesk
}

// ownerAfterChecks is the name this server holds its runs by, once it is known that it can write in its temporary directory (ADR-0238): a server that
// cannot does not start.
func ownerAfterChecks(p serverPlan, d wiring, addr net.Addr) (string, error) {
	if err := checkSpoolDir(d.tmpDir); err != nil {
		return "", err
	}
	return instanceName(p.opts.sources.instance, d, addr)
}

// kgsOf is the store of the KGs the runs write to: the served store, which has the staged apply the runs need, or what a test put in its place.
func kgsOf(on servedStore, d wiring) (ingestsvc.KGs, error) {
	kgs, ok := on.store.(ingestsvc.KGs)
	if !ok {
		return nil, kernel.Errorf(kernel.CodeInternal, "the store of the KGs has no staged apply, which the runs of the sources need")
	}
	if d.wrapKGs != nil {
		kgs = d.wrapKGs(kgs)
	}
	return kgs, nil
}

// kgBusyOf is the check of a start for the work of an administrator on its KG; a server with no life of the KGs has none.
func kgBusyOf(on servedStore) func(context.Context, graph.KGID) (string, error) {
	if on.kgAdmin == nil {
		return nil
	}
	return on.kgAdmin.KGBusy
}

// serveSources puts the reading of sources together (assembleSources) and, with -source-ingestion, starts the service of the runs over
// it and takes the runs over in the background. The function it gives closes the service and then the record of runs; it does nothing
// without -source-ingestion.
func serveSources(ctx context.Context, p serverPlan, d wiring, addr net.Addr, on servedStore) (func(), error) {
	kit, err := assembleSources(p.opts, d, addr, on.log)
	if err != nil || kit == nil {
		return func() {}, err
	}
	owner, err := ownerAfterChecks(p, d, addr)
	if err != nil {
		return func() {}, err
	}
	kgs, err := kgsOf(on, d)
	if err != nil {
		return func() {}, err
	}
	runs, closeRuns, err := openIngestStore(ctx, p.opts.pgLink(), d, partRuns)
	if err != nil {
		return func() {}, err
	}
	takeHeld(kit, on)
	on.records.set(on.store, runs.StoredRecords)
	on.records.setFirstApply(runs.RecordFirstApply)
	kit.audit = on.audit
	on.observe.alertDesk().attach(kit)
	keys := newHashKeys(runs, kgs, p.opts.sources.hashKeyFile, d, on.log)
	on.trials.set(ctx, runs, owner, kit.trial, keys.ForTrial)
	on.dups.setKeys(keys.For)
	cfg := ingestsvc.Config{Store: runs, KGs: kgs, Sources: kit, Registry: on.reg, KeysFor: keys.For,
		Clock: d.clock, IDs: d.ids, Owner: owner, Log: on.log, Guards: serviceGuards(runs), FirstApply: runs, ScheduleTick: ingestsvc.DefaultScheduleTick, RetakeTick: ingestsvc.DefaultRetakeTick, Spool: diskSpools(d.tmpDir), Hold: on.holdFunc(), StreamTick: ingestsvc.DefaultStreamTick, StreamWait: p.opts.sources.streamEvery}
	cfg.SignalTick, cfg.Signaled = ingestsvc.DefaultSignalTick, signalAudit(on.audit, d.clock, on.log)
	cfg.KGBusy = kgBusyOf(on)
	sink := newEventSink(on, p.opts.events, d.clock)
	cfg.Changed = changedHook(on, sink)
	cfg.Chunk, cfg.StreamStats = chunkHook(sink), streamStatsHook(on)
	cfg.KafkaStatus = on.kafka.status
	if sink != nil {
		cfg.Note, cfg.Sealed = sink.note, sink.sealed
	}
	cp, err := copyHook(p, d, on, kgs, runs)
	if err != nil {
		_ = closeRuns()
		return func() {}, err
	}
	cfg.Ended = endedOf(cp)
	service, err := ingestsvc.New(ctx, cfg)
	if err != nil {
		_ = closeRuns()
		return func() {}, err
	}
	on.dups.setValues(service.ObjectValues)
	on.dups.setRepresentatives(service.Representatives)
	on.dups.setRecompute(service.Recompute)
	service.SetDecisionScope(on.dups.scope)
	if on.follow != nil {
		on.follow.guardRuns(func(ctx context.Context, kg graph.KGID, set kernel.Hash, setNo int64) (int64, error) {
			return ingestsvc.RunBeforeMoveTo(ctx, runs, kg, ingestsvc.Definitions{No: setNo, Hash: set}, 0)
		})
	}
	keys.tellLegacyKGs(ctx)
	on.log.Info("praxium drives the runs of the sources", slog.String("owner", owner), slog.Int("max_running", ingestsvc.MaxRunning))
	if d.ingestReady != nil {
		d.ingestReady(service)
	}
	service.Resume()
	service.CheckEvery(p.opts.sources.checkEvery)
	stopKafka := startKafka(ctx, kit, service, on, on.holdFunc(), d.clock)
	return func() {
		stopKafka()
		on.trials.close()
		if err := service.Close(httpapi.DefaultGrace); err != nil {
			on.log.Warn("praxium left runs of the sources that did not stop in time", slog.String("error", err.Error()))
		}
		closeLogged(closeRuns, on.log)
	}, nil
}

// newEventSink makes the sink that turns what the runs tell into events of the log, nil when the server has no log.
func newEventSink(on servedStore, o eventOptions, clock kernel.Clock) *eventSink {
	if on.events == nil {
		return nil
	}
	return &eventSink{log: on.events, kgs: on.store, lg: on.log, reg: func() *model.Registry { return servedRegistry(on) },
		progress: progressGate{every: o.progress(), now: clock.Now}}
}

// changedHook is the hook that tells what a run came to: to the log of events (ADR-0184) and to the observability, which keeps its signals (ADR-0203). It is
// nil when there is nobody to tell.
func changedHook(on servedStore, sink *eventSink) func(ingestsvc.RunChange) {
	var tell []func(ingestsvc.RunChange)
	if sink != nil {
		tell = append(tell, sink.changed)
	}
	if on.observe != nil {
		tell = append(tell, on.observe.changed)
	}
	if on.dups != nil {
		tell = append(tell, on.dups.changed)
	}
	switch len(tell) {
	case 0:
		return nil
	case 1:
		return tell[0]
	}
	return func(c ingestsvc.RunChange) {
		for _, f := range tell {
			f(c)
		}
	}
}

// chunkHook tells the log of events what a run of events that was taken into the open run of its stream changed (ADR-0228); nil when there is no log.
func chunkHook(sink *eventSink) func(ingestsvc.RunChange) {
	if sink != nil {
		return sink.chunk
	}
	return nil
}

// streamStatsHook gives the observability the counts of the minutes of the streams (ADR-0228); nil when there is none.
func streamStatsHook(on servedStore) func(ingestsvc.StreamStat) {
	if on.observe == nil {
		return nil
	}
	return on.observe.streamStat
}

// endedOf is the hook after a run that the copy gives (ingestsvc.Config.Ended); none for a server that copies nowhere.
func endedOf(cp *falkorCopy) func(context.Context, int64, graph.KGID, ingest.FlowResult) {
	if cp == nil {
		return nil
	}
	return cp.ended
}

// copyHook is the copy of the KG into FalkorDB that follows a run: that of the desk of the graph stores when the server has one, else one over the flags of the
// server alone, else none (ADR-0172, ADR-0173).
func copyHook(p serverPlan, d wiring, on servedStore, kgs ingestsvc.KGs, runs *pgingest.Store) (*falkorCopy, error) {
	if on.graphs != nil {
		return on.graphs.cp, nil
	}
	if !p.opts.falkor.enabled() {
		return nil, nil
	}
	return newFalkorCopy(p.opts.falkor, d, kgs, runs, func() *model.Registry { return servedRegistry(on) }, on.log)
}

// serveRuns starts the graph stores and then the reading of sources and the service of the runs over it. The function it gives closes the
// service of the runs first and then the graph stores, which the service copies into after a run.
func serveRuns(ctx context.Context, p serverPlan, d wiring, addr net.Addr, on *servedStore) (func(), error) {
	var err error
	on.kafka = &kafkaHolder{}
	if on.events, err = newEventLog(ctx, d, on.store, on.log); err != nil {
		return func() {}, err
	}
	graphs, closeGraphs, err := serveGraphStores(ctx, p, d, *on)
	if err != nil {
		return func() {}, err
	}
	on.graphs = graphs
	kgAdmin, closeKGAdmin, err := serveKGAdmin(ctx, p, d, addr, *on)
	if err != nil {
		closeGraphs()
		return func() {}, err
	}
	on.kgAdmin = kgAdmin
	queries, closeQueries, err := serveQueries(ctx, p, d, *on)
	if err != nil {
		closeGraphs()
		return func() {}, err
	}
	on.queries = queries
	observing, closeObserve, err := serveObserve(ctx, p, d, *on)
	if err != nil {
		closeQueries()
		closeGraphs()
		return func() {}, err
	}
	on.observe = observing
	var closeDups func()
	on.dups, closeDups = serveDuplicates(ctx, d, *on, observing.pool, modelFolder(p.opts))
	closeSources, err := serveSources(ctx, p, d, addr, *on)
	if err == nil {
		observing.alertDesk().start() // after the sources: the first heartbeat goes out by what they put together
		on.dups.start()               // after the sources: the decisions are applied with what they give
	}
	if err != nil {
		closeDups()
		closeObserve()
		closeQueries()
		closeGraphs()
		return func() {}, err
	}
	return func() {
		closeSources()
		closeDups()
		closeObserve()
		closeQueries()
		closeKGAdmin()
		closeGraphs()
	}, nil
}

// servedRegistry is the model the server holds now, which the copy into FalkorDB names the rows by (ADR-0172).
func servedRegistry(on servedStore) *model.Registry {
	if on.held != nil {
		if h := on.held.now(); h != nil {
			return h.reg
		}
	}
	return on.reg
}

// takeHeld makes the runs of the kit take the bundle the server holds once it followed the head, and bring their KG to it (ADR-0156):
// the run of a set imported while the server runs follows it, as the next run always read the head (ADR-0133). The following is one that
// read the head after the run came, and the holder keeps the bundle of the run until it ends (ADR-0162).
func takeHeld(kit *sourceKit, on servedStore) {
	if on.follow == nil || on.held == nil {
		return
	}
	f, h := on.follow, on.held
	kit.take = func(ctx context.Context) (*held, error) {
		if _, err := f.followAfter(ctx, false); err != nil {
			return nil, err
		}
		return h.now(), nil
	}
	kit.keep = h.take
	if f.pg != nil {
		kit.bring = f.pg.bringKG
	}
}

// holdService chains the hook of the wiring that is given the service of the runs, so that the server which makes the service also holds
// it for its routes (ADR-0135). It gives the wiring to serve with and what holds the service once it is made: nil for a server without
// one. The hook is called in the goroutine that makes the service, before the routes are built.
func holdService(d wiring) (wiring, func() *ingestsvc.Service) {
	var held *ingestsvc.Service
	next := d.ingestReady
	d.ingestReady = func(s *ingestsvc.Service) {
		held = s
		if next != nil {
			next(s)
		}
	}
	return d, func() *ingestsvc.Service { return held }
}

// serviceGuards gives each run of the service the safeguards with the policy of the service (ADR-0130, D5): every reason stops the run
// unless its start accepted it. The service checks what a start accepts against the codes of the safeguards, so the policy is made; a
// policy that could not be made gives safeguards without one, which fail the run instead of letting it apply unchecked.
func serviceGuards(live ingest.LiveCounter) func(accept []string) ingest.Guard {
	return func(accept []string) ingest.Guard {
		policy, err := ingest.ServicePolicy(accept)
		if err != nil {
			return &ingest.Safeguard{Live: live}
		}
		return &ingest.Safeguard{Policy: policy, Live: live}
	}
}

// instanceName is the name the server holds runs as: -instance-name, or the host name and the port the server listens on, which a
// server that starts again on the same machine and port has again (in Kubernetes the host name of a pod is its name).
func instanceName(given string, d wiring, addr net.Addr) (string, error) {
	if given != "" {
		return given, nil
	}
	hostname := d.hostname
	if hostname == nil {
		hostname = os.Hostname
	}
	host, err := hostname()
	if err != nil || host == "" {
		return "", kernel.Errorf(kernel.CodeInvalidValue, "cannot tell the name of this machine, which the server holds the runs of the sources as: give -instance-name")
	}
	name := host
	if tcp, ok := addr.(*net.TCPAddr); ok {
		name += ":" + strconv.Itoa(tcp.Port)
	}
	if !instanceWord.MatchString(name) {
		return "", kernel.Errorf(kernel.CodeInvalidValue, "the name of this machine %q is not one the server can hold runs as: give -instance-name", host)
	}
	return name, nil
}

// Begin is what one run reads by, as the definitions and the secrets are now (ingestsvc.Sources).
func (k *sourceKit) Begin(ctx context.Context) (ingestsvc.Setup, error) {
	run, err := k.beginRun(ctx, nil)
	if err != nil {
		return nil, err
	}
	return run, nil
}

// SourceRevision is the revision of a source as the definitions are now (ingest.SourcePin): the definitions are read and compiled as a run reads them
// and nothing else is opened. A source that is not in them has none.
func (k *sourceKit) SourceRevision(ctx context.Context, source string) (string, error) {
	run, err := k.readDefinitions(ctx)
	var none *noSourcesError
	if errors.As(err, &none) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, p := range run.plans {
		if p.Source.ID == source {
			return p.SourceRevision(), nil
		}
	}
	return "", nil
}

// Defined is the sources of the definitions as they are now that have a mapping (ingestsvc.Catalog). The definitions are read and
// compiled as a run reads them, and nothing else is opened: a read of the sources needs no secret, no key and no name looked up. A
// definition store that holds no source has none.
func (k *sourceKit) Defined(ctx context.Context) ([]ingest.Source, error) {
	run, err := k.readDefinitions(ctx)
	var none *noSourcesError
	if errors.As(err, &none) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]ingest.Source, 0, len(run.plans))
	for _, p := range run.plans {
		out = append(out, p.Source)
	}
	return out, nil
}

// Plans, Registry and Reader are what the service of the runs reads of one run (ingestsvc.Setup).
func (r *sourceRun) Plans() []*ingest.Plan     { return r.plans }
func (r *sourceRun) Registry() *model.Registry { return r.registry }

// Exceptions are the decisions of people about pairs of objects of the definitions the run read (ingestsvc.ExceptionSetup).
func (r *sourceRun) Exceptions() []ingest.IdentityException {
	if r.bundle == nil {
		return nil
	}
	return r.bundle.exceptions
}
func (r *sourceRun) Reader(sourceID string) (ingest.PageReader, error) { return r.reader(sourceID) }

// holdKit is holdService for the assembly of the sources: it chains the hook that is given the kit, so that the server which makes the kit
// also holds it for the routes that reach the sources and the secrets (REQ-475, REQ-491). It gives nil for a server without one.
func holdKit(d wiring) (wiring, func() *sourceKit) {
	var held *sourceKit
	next := d.sourcesReady
	d.sourcesReady = func(k *sourceKit) {
		held = k
		if next != nil {
			next(k)
		}
	}
	return d, func() *sourceKit { return held }
}

// eventStater is a store that keeps the key of the ids of events and the count of the starts of the server across restarts (the PostgreSQL store).
type eventStater interface {
	EventLogState(ctx context.Context, fresh []byte) ([]byte, int64, error)
}

// newEventLog makes the log of events of the server. The events are in its memory and a restart loses them, but with a PostgreSQL store the key the ids
// are made with and the number of the start are kept in the database (ADR-0212): the ids of before the restart are still read, and answered as "the server
// was restarted" (410, stale.since_too_old) and not as the ids of another log. The other stores make a new key at every start.
func newEventLog(ctx context.Context, d wiring, store graph.Store, log *slog.Logger) (*events.Log, error) {
	cfg := events.Config{Clock: d.clock, Bytes: productBytes()}
	if st, ok := store.(eventStater); ok {
		fresh := make([]byte, 16)
		cfg.Bytes.Fill(fresh)
		key, epoch, err := st.EventLogState(ctx, fresh)
		if err != nil {
			return nil, kernel.Wrap(kernel.CodeInternal, err, "the key of the ids of events cannot be kept")
		}
		cfg.Key, cfg.Epoch = key, uint32(epoch)
		log.Info("praxium keeps the ids of events across restarts", slog.Int64("start", epoch))
	}
	return events.NewLog(cfg)
}
