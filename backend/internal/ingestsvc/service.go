package ingestsvc

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// Service is the service of the runs of a server. Make it with New and close it with Close when the server goes down.
type Service struct {
	cfg Config
	// ctx is the life of the service: the server's, until Close. A run is driven with it, so a server that goes down leaves its runs
	// where they are (ADR-0129 decision 8).
	ctx  context.Context
	stop context.CancelFunc
	// slots holds a token for each run that is driven now (MaxRunning).
	slots chan struct{}
	// making keeps two starts of this server from making the KG main twice.
	making sync.Mutex
	mu     sync.Mutex
	closed bool
	// driven are the runs this service drives now, by number.
	driven map[int64]*driven
	wg     sync.WaitGroup
	// breaker keeps the sources that failed again and again from being reached for a while (REQ-112); it is in memory.
	breaker *ingest.Breaker
	// health is how the last check of each source came out (CheckSources); it is in memory.
	health map[string]ConnectionState
	// streams are the events gathered for each source of a KG that no run applies yet (stream.go); they are in memory.
	streams streamBuffers
	// pushes remembers the ids of the events of the envelopes that were received (REQ-224); it is in memory.
	pushes *pushLedger
	// kept are the rows that runs of an envelope or of a refresh read by, for the runs that are not over: a run that waits for its review
	// is taken up again by its number, and its rows are not in the record of runs (keepVia, viaOf).
	kept map[int64]*readVia
}

// driven is a run this service drives: the person's cancel, closed once.
type driven struct {
	cancel chan struct{}
	once   sync.Once
}

func (d *driven) close() { d.once.Do(func() { close(d.cancel) }) }

// New makes the service. ctx is the life of the server: when it ends, every run the service drives is left where it is for the next
// server to take over.
func New(ctx context.Context, cfg Config) (*Service, error) {
	if err := cfg.check(); err != nil {
		return nil, err
	}
	if cfg.Poll <= 0 {
		cfg.Poll = DefaultPoll
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.ReviewLimit <= 0 {
		cfg.ReviewLimit = DefaultReviewLimit
	}
	if cfg.ReviewSweep <= 0 {
		cfg.ReviewSweep = DefaultReviewSweep
	}
	life, stop := context.WithCancel(ctx)
	s := &Service{cfg: cfg, ctx: life, stop: stop, slots: make(chan struct{}, MaxRunning), driven: map[int64]*driven{},
		breaker: ingest.NewBreaker(0, 0), health: map[string]ConnectionState{}, pushes: newPushLedger(), kept: map[int64]*readVia{}}
	s.streams.init(cfg)
	s.wg.Add(1)
	go s.sweepReviews()
	if cfg.StreamTick > 0 {
		s.wg.Add(1)
		go s.runStreams()
	}
	if cfg.ScheduleTick > 0 {
		s.wg.Add(1)
		go s.runSchedules()
	}
	return s, nil
}

// RunID is the number of a run. It is never given to another run.
type RunID = int64

// The codes of the service. A code is never renamed or reused.
const (
	// CodeServiceClosed is a call to a service whose server is going down.
	CodeServiceClosed kernel.Code = "ingest_service_closed"
)

// ReasonAwaitingReview is the Reason of an OpenRunError whose run waits for a person to confirm or discard it (a first apply held for its review, or a start
// that asked for the review): a source with such a run starts no other until it is settled or expires (ADR-0218).
const ReasonAwaitingReview = "awaiting_review"

// OpenRunError is a start of a source that has a run that is not over (ingest.CodeRunOpen): Existing is that run. Reason says why the run is not over when it
// waits for a person (ReasonAwaitingReview), and RetryAfter when the start may be made again at the latest: the run expires after the review limit; zero
// when it is not known. The sender of a push or a refresh that is refused with it was not taken in: it sends the rows again then.
type OpenRunError struct {
	Existing   RunID
	Reason     string
	RetryAfter time.Duration
	err        error
}

func (e *OpenRunError) Error() string { return e.err.Error() }
func (e *OpenRunError) Unwrap() error { return e.err }

// ExistingRun is the run a refused start met, when the start was refused because the source has a run that is not over.
func ExistingRun(err error) (RunID, bool) {
	var o *OpenRunError
	if errors.As(err, &o) {
		return o.Existing, true
	}
	return 0, false
}

// acceptWord is the form of the reason code of a safeguard.
var acceptWord = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// MaxAccept is how many safeguards a start may accept.
const MaxAccept = 16

// checkAccept checks the safeguards a start accepts and gives them sorted, each once.
func checkAccept(accept []string) ([]string, error) {
	if len(accept) > MaxAccept {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "a start accepts at most %d safeguards, not %d", MaxAccept, len(accept))
	}
	known := map[string]bool{}
	for _, c := range ingest.GuardCodes() {
		known[c] = true
	}
	seen := map[string]bool{}
	out := []string{}
	for _, a := range accept {
		if !acceptWord.MatchString(a) {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "%q is not the reason code of a safeguard (lowercase letters, digits and _)", a)
		}
		if !known[a] {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "%q is not a reason the safeguards give: they are %v", a, ingest.GuardCodes())
		}
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Start starts a run of the source in the KG (its id, its name or main) and gives its number. The definitions, the secrets and the model
// are read as they are now; a source that is not in them, that a server does not read, or whose reader cannot be made is refused before
// any run is opened. The KG main is made when there is none (D6); another KG that is not there is graph.CodeKGNotFound. The source is put
// to the KG. A source that has a run that is not over is refused with ingest.CodeRunOpen and that run (ExistingRun). The run is driven in
// the background; beyond MaxRunning it waits for a place.
func (s *Service) Start(ctx context.Context, kg, source string, accept []string) (RunID, error) {
	return s.StartApply(ctx, kg, source, accept, ingest.ApplyAutomatic)
}

// StartApply is Start with the way the run is applied: ingest.ApplyAutomatic (or empty), or ingest.ApplyAfterConfirmation, where the run
// computes and shows its difference and waits for Confirm or Discard (ADR-0183).
func (s *Service) StartApply(ctx context.Context, kg, source string, accept []string, mode string) (RunID, error) {
	return s.startRun(ctx, runStart{kg: kg, source: source, accept: accept, mode: mode, trigger: ingest.TriggerManual})
}

// StartRead is StartApply with whether every dataset is read whole: whole true reads the incremental datasets of the source whole too, which
// is the comparison that finds what is gone from them (REQ-124). A source that has no incremental dataset is read whole whatever it says.
func (s *Service) StartRead(ctx context.Context, kg, source string, accept []string, mode string, whole bool) (RunID, error) {
	return s.startRun(ctx, runStart{kg: kg, source: source, accept: accept, mode: mode, trigger: ingest.TriggerManual, whole: whole})
}

// runStart is what a run is started with. trigger is who started it: a person (ingest.TriggerManual), a schedule (ingest.TriggerSchedule), an
// envelope (ingest.TriggerPush), a refresh (ingest.TriggerRefresh) or the events of a stream (ingest.TriggerStream, with events). whole reads
// every dataset whole. via is where the pages come from for a run that does not read its source the usual way (nil for the usual).
type runStart struct {
	kg, source string
	accept     []string
	mode       string
	trigger    string
	whole      bool
	events     *ingest.EventReader
	via        *readVia
}

// startRun is Start of a run that something started.
func (s *Service) startRun(ctx context.Context, rs runStart) (RunID, error) {
	kg, source, accept, mode, trigger, events, via := rs.kg, rs.source, rs.accept, rs.mode, rs.trigger, rs.events, rs.via
	if err := s.open(); err != nil {
		return 0, err
	}
	switch mode {
	case "", ingest.ApplyAutomatic, ingest.ApplyAfterConfirmation:
	default:
		return 0, kernel.Errorf(kernel.CodeInvalidValue, "%q is not a way to apply a run", mode)
	}
	accepted, err := checkAccept(accept)
	if err != nil {
		return 0, &acceptError{err}
	}
	if mode, err = s.heldFirst(ctx, source, mode); err != nil {
		return 0, err
	}
	setup, err := s.cfg.Sources.Begin(ctx)
	if err != nil {
		return 0, err
	}
	j, err := s.prepare(ctx, setup, kg, source, via)
	if err != nil {
		_ = setup.Close()
		return 0, err
	}
	kind := runKindOf(planOf(setup.Plans(), source), rs.whole)
	if events != nil {
		j.reader, kind = events, ingest.RunKindStream
	}
	open := ingest.RunOpen{KG: j.kg, Source: source, DefinitionSet: j.plans.DefinitionSet(), Owner: s.cfg.Owner, Term: RunTerm, ApplyMode: mode, Trigger: trigger,
		Kind: kind}
	if j.held != nil {
		open.SetNo, open.SetHash = j.set.No, j.set.Hash
	}
	lease, err := s.cfg.Store.OpenRunAsked(ctx, open, accepted)
	if err != nil {
		_ = setup.Close()
		return 0, s.openRefused(ctx, err, j.kg, source)
	}
	j.lease, j.accept, j.unwatched = lease, accepted, unwatchedTrigger(trigger)
	// the rows are written before the run is driven and before the sender is told it was accepted: a failure here ends the run and is the sender's error
	if err := s.keepInput(ctx, lease.No, via); err != nil {
		return 0, s.rowsNotKept(ctx, lease, j, err)
	}
	s.keepVia(ctx, lease.No, via)
	s.cfg.Log.Info("praxium started a run of a source", slog.Int64("run", lease.No), slog.String("kg", j.kg.String()), slog.String("source", source))
	return lease.No, s.launch(j)
}

// rowsNotKept ends a run whose rows could not be written, as failed with CodeRowsNotKept, and gives the error the sender is answered with: the push
// is not accepted, and the run does not stay open (a source with a run that is not over refuses the next push).
func (s *Service) rowsNotKept(ctx context.Context, lease ingest.RunLease, j *job, cause error) error {
	_ = j.setup.Close()
	end := ingest.RunEnd{Stage: ingest.RunFailed, Class: ingest.EndTransient, Code: string(CodeRowsNotKept),
		Reason: "the rows of the run could not be written to the database: send them again"}
	if err := s.cfg.Store.EndRunEmptied(ctx, lease, end); err != nil {
		s.cfg.Log.Warn("praxium could not end a run whose rows were not kept", slog.Int64("run", lease.No), slog.String("error", err.Error()))
	}
	s.cfg.Log.Warn("praxium did not accept the rows of a run: they could not be written", slog.Int64("run", lease.No), slog.String("error", cause.Error()))
	return kernel.Wrap(CodeRowsNotKept, cause, "the rows were not accepted: they could not be written to the database; send them again")
}

// job is a run the service is about to drive: what it reads by, the definition set it took (held is nil for sources that hold none) and
// the lease it holds.
type job struct {
	setup  Setup
	held   HeldSources
	set    Definitions
	kg     graph.KGID
	plans  *ingest.PlanBundle
	reader ingest.PageReader
	app    *graph.Applier
	lease  ingest.RunLease
	accept []string
	// source is the source the run reads, for the breaker; empty for a run taken over.
	source string
	// unwatched is a run no person started (a schedule did): a safeguard that stops it holds it for its review.
	unwatched bool
}

// prepare makes what a start drives the run with: the plan of the source, its reader, the KG (brought to the set of the run), the source
// put to it, the bundle of the plans of the sources of the KG and the writer of the KG.
func (s *Service) prepare(ctx context.Context, setup Setup, kgRef, source string, via *readVia) (*job, error) {
	plan := planOf(setup.Plans(), source)
	if plan == nil {
		return nil, kernel.Errorf(kernel.CodeNotFound, "the definitions have no source %q with a mapping; import it with praxium ingest import", source)
	}
	if plan.Source.Disabled {
		return nil, kernel.Errorf(CodeSourceDisabled, "the source %q is disabled in its definition; store it without \"disabled\": true to run it", source)
	}
	reaches := via.reaches()
	if reaches {
		if err := s.mayReach(plan.Source); err != nil {
			return nil, err
		}
	}
	reader, err := via.readerOf(setup, source)
	if err != nil {
		return nil, err
	}
	held, set := s.setOf(setup)
	kg, err := s.kgFor(ctx, kgRef, set.Hash)
	if err != nil {
		return nil, err
	}
	if err := s.bringAtOpen(ctx, kg, held, setup, set); err != nil {
		return nil, err
	}
	if _, err := s.cfg.Store.PutSource(ctx, kg, source, datasetsOf(plan)); err != nil {
		return nil, err
	}
	j, err := s.jobFor(ctx, setup, kg, source, reader)
	if j != nil && reaches {
		j.source = source
	}
	return j, err
}

// setOf is the definition set of a run: the one of its setup (ADR-0156), or, for sources that hold none, no number and the hash a KG the
// service makes is made with (DefinitionSet, or the hash of the model of the run).
func (s *Service) setOf(setup Setup) (HeldSources, Definitions) {
	if held, ok := s.cfg.Sources.(HeldSources); ok {
		return held, held.DefinitionsOf(setup)
	}
	set := Definitions{Hash: setup.Registry().Hash()}
	if s.cfg.DefinitionSet != nil {
		set.Hash = s.cfg.DefinitionSet()
	}
	return nil, set
}

// openRefused is the error of a start whose run was not opened: a source with a run that is not over names that run.
func (s *Service) openRefused(ctx context.Context, err error, kg graph.KGID, source string) error {
	if kernel.CodeOf(err) != ingest.CodeRunOpen {
		return err
	}
	runs, lerr := s.cfg.Store.ListRuns(ctx, ingest.RunFilter{KG: kg, Source: source, Stages: openStages(), Limit: 1})
	if lerr != nil || len(runs) == 0 {
		// the run ended in the meantime: the start is refused all the same, and may be made again
		return err
	}
	open := &OpenRunError{Existing: runs[0].No, err: kernel.Errorf(ingest.CodeRunOpen, "the source %q has the run %d, which is not over", source, runs[0].No)}
	if runs[0].Stage == ingest.RunAwaitingConfirmation {
		// the run waits for a person and goes on only when it is confirmed or discarded, or expires: the sender is told so, and when to come back at the latest
		open.Reason, open.RetryAfter = ReasonAwaitingReview, s.reviewEndsIn()
	}
	return open
}

// reviewEndsIn is when a run that waits for its review is over at the latest: its limit. The run expires by the clock of the database from the time it was
// last written, which the service does not read, so the time left is at most this and the sender may ask again sooner.
func (s *Service) reviewEndsIn() time.Duration {
	if s.cfg.ReviewLimit <= 0 {
		return DefaultReviewLimit
	}
	return s.cfg.ReviewLimit
}

// openStages are the stages of a run that is not over.
func openStages() []ingest.RunStage {
	open := []ingest.RunStage{}
	for _, st := range ingest.RunStages() {
		if !st.Over() {
			open = append(open, st)
		}
	}
	return open
}

// planOf is the plan of the source, or nil.
func planOf(plans []*ingest.Plan, source string) *ingest.Plan {
	for _, p := range plans {
		if p.Source.ID == source {
			return p
		}
	}
	return nil
}

func datasetsOf(p *ingest.Plan) []string {
	out := make([]string, 0, len(p.Source.Datasets))
	for _, d := range p.Source.Datasets {
		out = append(out, d.ID)
	}
	return out
}

// kgFor is the KG a start names: the one there is, or main made now when there is none (D6) with the definition set of the run (set: its
// effective hash), whose model the store makes it from (ADR-0145, ADR-0156).
func (s *Service) kgFor(ctx context.Context, ref string, set kernel.Hash) (graph.KGID, error) {
	if ref == "" {
		return graph.KGID{}, kernel.Errorf(kernel.CodeInvalidValue, "a run is the run of a source of a KG: name the KG")
	}
	kg, err := s.cfg.KGs.GetKG(ctx, ref)
	if err == nil || kernel.CodeOf(err) != graph.CodeKGNotFound || ref != graph.MainAlias {
		return kg.ID, err
	}
	s.making.Lock()
	defer s.making.Unlock()
	if kg, err = s.cfg.KGs.GetKG(ctx, ref); err == nil || kernel.CodeOf(err) != graph.CodeKGNotFound {
		return kg.ID, err
	}
	id, err := kernel.NewID[graph.KGKind](s.cfg.IDs, "kg")
	if err != nil {
		return graph.KGID{}, err
	}
	kg, err = s.cfg.KGs.CreateKG(ctx, graph.KG{ID: id, Name: graph.MainAlias, Role: graph.RoleProduction, State: graph.StateBuilding,
		DefinitionSetHash: set, CreatedAt: s.cfg.Clock.Now()})
	if err == nil {
		s.cfg.Log.Info("praxium made the KG main for a run", slog.String("kg", kg.ID.String()))
	}
	return kg.ID, err
}

// bundle is the bundle of the plans of the sources put to the KG that the definitions have (D3): the computation of a run reads the records
// of every source of its KG, each by the mapping of its own source. What waits for a source of the definitions that the KG has not collected is told
// apart from a problem of the rows (REQ-478): a source is collected when a run of it has been applied to the KG (AppliedSources), not when a run of it
// was started, so that a first start that failed or was refused does not turn the waiting into problems (ADR-0218). The source the run is of is never
// waited for: its own rows that find no object are problems. Each source that is not collected has the reason it is not (not yet ingested, disabled in its
// definition, or on hold or cut off).
func (s *Service) bundle(ctx context.Context, kg graph.KGID, source string, plans []*ingest.Plan) (*ingest.PlanBundle, error) {
	nos, err := s.cfg.Store.SourcesOf(ctx, kg)
	if err != nil {
		return nil, err
	}
	applied, err := s.cfg.Store.AppliedSources(ctx, kg)
	if err != nil {
		return nil, err
	}
	byID, kept := map[string]*ingest.Plan{}, map[string]int64{}
	var uncollected []*ingest.Plan
	why := map[string]string{}
	for _, p := range plans {
		id := p.Source.ID
		if no, ok := nos[id]; ok {
			byID[id], kept[id] = p, no
		}
		if applied[id] || id == source {
			continue
		}
		uncollected = append(uncollected, p)
		why[id] = s.notCollectedBecause(p.Source)
	}
	b, err := ingest.NewPlanBundleByID(byID, kept)
	if err != nil {
		return nil, err
	}
	return b.WithUncollectedBecause(uncollected, why), nil
}

// notCollectedBecause is why a source that was not collected is not running now: it is disabled in its definition, or an operator put it on hold or its breaker
// cut it off, or nothing stops it and it has not run yet.
func (s *Service) notCollectedBecause(src ingest.Source) string {
	switch {
	case src.Disabled:
		return ingest.WaitSourceDisabled
	case s.cfg.Hold != nil && s.cfg.Hold(src.ID):
		return ingest.WaitSourceHeld
	}
	if _, open := s.breaker.Open(src.ID, s.cfg.Clock.Now()); open {
		return ingest.WaitSourceHeld
	}
	return ingest.WaitNotYetIngested
}

// open refuses a call to a service that is closed.
func (s *Service) open() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return kernel.Errorf(CodeServiceClosed, "the server is going down: the run is not started")
	}
	return nil
}

// Cancel asks the run to cancel. The ask is kept in the record of runs, so that the server that drives the run sees it at its next read
// (Poll); when it is this server, the run is told at once. A run that is not there is not found, and one that is over is
// ingest.CodeRunStage. Where the cancel is taken is the runner's rule (ADR-0129 decision 8): once the apply is complete, the run goes on to
// its end.
func (s *Service) Cancel(ctx context.Context, no RunID) error {
	if rec, err := s.cfg.Store.ReadRun(ctx, no); err == nil && rec.Stage == ingest.RunAwaitingConfirmation {
		// a run that waits for its review is driven by no one: the cancel ends it
		return s.endReview(ctx, no, ingest.RunEnd{Stage: ingest.RunCanceled, Code: string(ingest.CodeRunCanceled)})
	}
	if err := s.cfg.Store.AskCancel(ctx, no); err != nil {
		return err
	}
	s.mu.Lock()
	d := s.driven[no]
	s.mu.Unlock()
	if d != nil {
		d.close()
	}
	return nil
}

// Close leaves every run the service drives where it is and waits for them to come back, at most wait. A run left this way is taken over
// by the next server (Resume).
func (s *Service) Close(wait time.Duration) error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.stop()
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-done:
		return nil
	case <-t.C:
		return kernel.Errorf(kernel.CodeInternal, "the runs did not come back within %s; they are left where they are", wait)
	}
}

// heldFirst makes the first run of a source that a set of a high grade reaches wait for its review, whoever started it (REQ-220, REQ-418). A source that no such set
// reaches, or a run that waits for its review already, keeps its way. A record that cannot be read refuses the start: the run would otherwise go on without the review.
func (s *Service) heldFirst(ctx context.Context, source, mode string) (string, error) {
	if s.cfg.FirstApply == nil || mode == ingest.ApplyAfterConfirmation {
		return mode, nil
	}
	grade, pending, err := s.cfg.FirstApply.FirstApplyPending(ctx, source)
	if err != nil {
		return mode, err
	}
	if !pending {
		return mode, nil
	}
	s.cfg.Log.Info("praxium holds the first run of a source with a set of a high grade for its review", slog.String("source", source), slog.String("grade", grade))
	return ingest.ApplyAfterConfirmation, nil
}

// runKindOf is the kind of a run: incremental when the source has a dataset that is read after a cursor and the run is not asked to read
// everything whole, full otherwise (ingest.RunKindFull, which reads every dataset whole).
func runKindOf(plan *ingest.Plan, whole bool) string {
	if whole || plan == nil {
		return ingest.RunKindFull
	}
	for _, ds := range plan.Source.Datasets {
		if ds.IsIncremental() {
			return ingest.RunKindIncremental
		}
	}
	return ingest.RunKindFull
}
