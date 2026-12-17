package ingestsvc

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The signals of the receiving webhooks of the kind signal (ADR-0107, ADR-0256 decision 3): a signal says "the source changed, read it again" and carries nothing. The
// record keeps one mark for each source of each KG, the time of the first signal that has not been answered and where it came from. A signal that comes while the mark is
// there changes nothing, so signals that come while a run of the source is going on, or soon after one, are one mark and make one run. The run that answers it is an ordinary
// start (startRun): the hold, the windows, the breaker, the disabled source, the open run, the first-run review and the rest of what any run is refused by apply to it, and a
// start that is refused leaves the mark where it was, so the signal takes effect as soon as nothing refuses the run any more.
//
// Where the first signal that waits came from (the webhook and the Webhook-Id of its message) and the last cause that refused its run are kept in the record, in the row of the
// mark (ADR-0256 decision 8, migration 0037), so they are said by any server and after a server was started again. What a server keeps in its memory is only when it looks again.

const (
	// DefaultSignalTick is how often the service looks for marks that wait for a run, and DefaultSignalWindow how long after the start of the last run of a source
	// (whoever started it) the run of a mark may start: a source that is signalled again and again is read once in this time.
	DefaultSignalTick   = time.Second
	DefaultSignalWindow = 10 * time.Second
	// signalBackoffMin and signalBackoffMax are how long a mark whose run was refused is left alone before the next try: the first wait is the minimum and each refusal for the
	// same cause doubles it up to the maximum. A run that ends, and a new mark, end the wait, since what refused the run may be gone then.
	signalBackoffMin = 2 * time.Second
	signalBackoffMax = 30 * time.Second
)

// SignalStore is the record of runs that can keep the mark of a signal. It is the record the service has in its Store when it can; a server that has none refuses the signal.
type SignalStore interface {
	// Signal puts the mark on the source in every KG that has it, where it is not already there, with where the signal came from (ref).
	Signal(ctx context.Context, sourceID, ref string) error
	// PendingSignals gives the marks of the source ("" for all of them), the oldest first.
	PendingSignals(ctx context.Context, sourceID string) ([]ingest.PendingSignal, error)
	// TakeSignal clears the mark of the source in the KG and gives it; false when there was none (another server took it).
	TakeSignal(ctx context.Context, kg graph.KGID, sourceID string) (ingest.PendingSignal, bool, error)
	// PutSignalBack puts a mark that was taken back, where there is none now.
	PutSignalBack(ctx context.Context, p ingest.PendingSignal) error
	// NoteSignalRefusal keeps why the run of the signal of the source in the KG was refused (nil for none) and says whether it is another cause (another code) than the one kept.
	NoteSignalRefusal(ctx context.Context, kg graph.KGID, sourceID string, r *ingest.SignalRefusal) (bool, error)
	// SignalStates gives what the record keeps of the signals of a source, in each KG that has it.
	SignalStates(ctx context.Context, sourceID string) ([]ingest.SignalState, error)
}

// SignalNote is what the service tells of a signal: the run it started (Run), or the cause that refused it (Refused, the first time it is told, and again when it changes).
type SignalNote struct {
	Source, KG, Ref string
	Run             int64
	Refused         *SignalRefusal
}

// SignalRefusal is why the run of a signal was not started: the code of the refusal and its words, and when it was the last time. It is kept in the record.
type SignalRefusal = ingest.SignalRefusal

// SourceSignal is what a reader sees of the signals of a source that has a webhook of the kind signal: whether a signal waits, since when and from where, and the cause that
// refused its run the last time.
type SourceSignal struct {
	Pending bool
	Since   time.Time
	Ref     string
	Refused *SignalRefusal
}

// signalBook keeps what the server needs to look again at the marks: when a source whose run was refused is tried again and how long the last wait was, the marks that are
// taken off while their run is being made (they are still waiting for a reader of the source), and the way to wake the look.
type signalBook struct {
	mu     sync.Mutex
	until  map[string]time.Time
	step   map[string]time.Duration
	trying map[string]signalTry
	wake   chan struct{}
}

func newSignalBook() *signalBook {
	return &signalBook{until: map[string]time.Time{}, step: map[string]time.Duration{}, trying: map[string]signalTry{}, wake: make(chan struct{}, 1)}
}

// waiting says that the source is in the wait that follows a refusal.
func (b *signalBook) waiting(source string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return now.Before(b.until[source])
}

// backOff starts the next wait of a source whose run was refused: twice the last, from the minimum to the maximum.
func (b *signalBook) backOff(source string, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	step := min(max(2*b.step[source], signalBackoffMin), signalBackoffMax)
	b.step[source], b.until[source] = step, now.Add(step)
}

// settled ends the waiting of a source whose run started.
func (b *signalBook) settled(source string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.until, source)
	delete(b.step, source)
}

// kick ends every wait and wakes the look: something that may have lifted a refusal happened (a run ended).
func (b *signalBook) kick() {
	b.mu.Lock()
	clear(b.until)
	clear(b.step)
	b.mu.Unlock()
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// tryOf and endTry keep that the mark of a source is off while its run is made, so that a reader sees it waiting all the time.
func (b *signalBook) tryOf(source string, since time.Time, ref string) {
	b.mu.Lock()
	b.trying[source] = signalTry{since: since, ref: ref}
	b.mu.Unlock()
}

func (b *signalBook) endTry(source string) {
	b.mu.Lock()
	delete(b.trying, source)
	b.mu.Unlock()
}

func (b *signalBook) tryingOf(source string) (signalTry, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t, ok := b.trying[source]
	return t, ok
}

// signalTry is a mark that is off for the moment its run is made: its time and where it came from.
type signalTry struct {
	since time.Time
	ref   string
}

// maxMessageID is how much of the id of a message a run keeps of it.
const maxMessageID = 128

// signalRef is where a signal came from, as the run it starts says it: the webhook and the Webhook-Id of the message (the webhook alone when the sender sent none).
func signalRef(webhook, message string) string {
	if len(message) > maxMessageID {
		message = message[:maxMessageID]
	}
	if message = strings.ToValidUTF8(strings.TrimSpace(message), ""); message == "" {
		return webhook
	}
	return webhook + "/" + message
}

// Signal marks that a source changed, for the entrance of the webhooks (hookin.SignalSink), and wakes the look for the marks so that the run is started at once when nothing
// stops it. It answers the sender with the mark, not with the run: whether a run started or the signal waits is what the source and its runs say. A record of runs that cannot
// keep the mark says so.
func (s *Service) Signal(ctx context.Context, sourceID, webhook, message string) error {
	st, ok := s.cfg.Store.(SignalStore)
	if !ok {
		return kernel.Errorf(kernel.CodeUnsupported, "the record of the runs of this server cannot keep the signal of a source")
	}
	ref := signalRef(webhook, message)
	if err := st.Signal(ctx, sourceID, ref); err != nil {
		return err
	}
	marks, err := st.PendingSignals(ctx, sourceID)
	if err != nil {
		return err
	}
	if len(marks) == 0 { // a source that was never run is in no KG yet: it is put to the KG of the schedules, and the mark is made again
		if err := s.putForSignal(ctx, sourceID); err != nil {
			return err
		}
		if err := st.Signal(ctx, sourceID, ref); err != nil {
			return err
		}
	}
	select {
	case s.signals.wake <- struct{}{}:
	default:
	}
	return nil
}

// signalKG is the KG the first signal of a source that is in no KG puts it to.
func (s *Service) signalKG() string {
	if s.cfg.ScheduleKG != "" {
		return s.cfg.ScheduleKG
	}
	return graph.MainAlias
}

// putForSignal puts a source that is in no KG to the KG of the schedules, so that a signal has a mark to wait on. A source the definitions do not have is not found.
func (s *Service) putForSignal(ctx context.Context, sourceID string) error {
	setup, err := s.cfg.Sources.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = setup.Close() }()
	plan := planOf(setup.Plans(), sourceID)
	if plan == nil {
		return kernel.Errorf(kernel.CodeNotFound, "the definitions have no source %q with a mapping", sourceID)
	}
	_, set := s.setOf(setup)
	kg, err := s.kgFor(ctx, s.signalKG(), set.Hash)
	if err != nil {
		return err
	}
	_, err = s.cfg.Store.PutSource(ctx, kg, sourceID, datasetsOf(plan))
	return err
}

// runSignals answers the marks every SignalTick, and when a signal wakes it, until the service is closed.
func (s *Service) runSignals() {
	defer s.wg.Done()
	t := time.NewTicker(s.cfg.SignalTick)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		case <-s.signals.wake:
		}
		if _, err := s.AnswerSignals(s.ctx); err != nil && s.ctx.Err() == nil {
			s.cfg.Log.Warn("praxium could not look at the signals of the sources", slog.String("error", ingest.CauseText(err)))
		}
	}
}

// AnswerSignals looks once at the marks that wait and starts the run of each that nothing holds back. It gives the numbers of the runs it started.
func (s *Service) AnswerSignals(ctx context.Context) ([]RunID, error) {
	st, ok := s.cfg.Store.(SignalStore)
	if !ok {
		return nil, nil
	}
	marks, err := st.PendingSignals(ctx, "")
	if err != nil {
		return nil, err
	}
	var started []RunID
	for _, p := range marks {
		if no, ok := s.answerSignal(ctx, st, p); ok {
			started = append(started, no)
		}
	}
	return started, nil
}

// answerSignal starts the run of one mark when it may start: no run of the source in the KG is open, the last run of it began longer ago than the window, nothing that
// refuses every start (a hold, the windows of the source, its breaker, its definition) is there now, and the wait that follows a refusal is over. The mark stays until the run is
// made: it is taken just before the start, so a signal that comes while the run is made is kept for the next one, and while it is off a reader still sees it waiting (tryOf); a
// start that is refused puts it back with its time, tells the cause and waits longer before the next try.
func (s *Service) answerSignal(ctx context.Context, st SignalStore, p ingest.PendingSignal) (RunID, bool) {
	now := s.cfg.Clock.Now()
	if s.signals.waiting(p.Source, now) {
		return 0, false
	}
	if s.signalWaitsForRuns(ctx, p, now) {
		return 0, false // a run is going on, or one began a moment ago: the mark waits and the next look answers it
	}
	if err := s.signalBlocked(ctx, p.Source); err != nil {
		s.refuseSignal(ctx, p, err, now)
		return 0, false
	}
	return s.startSignalRun(ctx, st, p, now)
}

// signalWaitsForRuns says whether the runs of the source keep the mark waiting: one is not over, or one began less than the window ago (or they cannot be read).
func (s *Service) signalWaitsForRuns(ctx context.Context, p ingest.PendingSignal, now time.Time) bool {
	recent, err := s.cfg.Store.ListRuns(ctx, ingest.RunFilter{KG: p.KG, Source: p.Source, Limit: 1})
	return err != nil || (len(recent) > 0 && (!recent[0].Stage.Over() || now.Before(recent[0].StartedAt.Add(s.signalWindow()))))
}

// startSignalRun takes the mark off and starts the run for it; a start that is refused puts the mark back.
func (s *Service) startSignalRun(ctx context.Context, st SignalStore, p ingest.PendingSignal, now time.Time) (RunID, bool) {
	taken, ok, err := st.TakeSignal(ctx, p.KG, p.Source)
	if err != nil || !ok {
		return 0, false
	}
	ref := taken.Ref
	s.signals.tryOf(p.Source, taken.Since, ref)
	defer s.signals.endTry(p.Source)
	mode, reason := s.signalMode(ctx, p.Source)
	no, err := s.startRun(ctx, runStart{kg: p.KG.String(), source: p.Source, mode: mode, reason: reason, trigger: ingest.TriggerWebhookSignal, ref: ref})
	if err != nil {
		if perr := st.PutSignalBack(context.WithoutCancel(ctx), taken); perr != nil {
			s.cfg.Log.Error("praxium could not put the mark of a signal back", slog.String("source", p.Source), slog.String("error", ingest.CauseText(perr)))
		}
		if _, open := ExistingRun(err); !open {
			s.refuseSignal(ctx, p, err, now)
		}
		return 0, false
	}
	if _, err := st.NoteSignalRefusal(ctx, p.KG, p.Source, nil); err != nil {
		s.cfg.Log.Warn("praxium could not clear the cause that refused the run of a signal", slog.String("source", p.Source), slog.String("error", ingest.CauseText(err)))
	}
	s.signals.settled(p.Source)
	s.cfg.Log.Info("praxium started the run a signal asks for", slog.Int64("run", no), slog.String("source", p.Source), slog.String("kg", p.KG.String()))
	if s.cfg.Signaled != nil {
		s.cfg.Signaled(SignalNote{Source: p.Source, KG: p.KG.String(), Ref: ref, Run: no})
	}
	return no, true
}

// signalBlocked says why no start of the source would be accepted now, from what every start asks first (the definition, the hold, the windows, the breaker), without opening
// anything: a mark whose source is held is not tried again and again, which would log what a start logs each time. A source the definitions lack is left to the start to name.
func (s *Service) signalBlocked(ctx context.Context, source string) error {
	defined, err := s.defined(ctx)
	if err != nil {
		return nil
	}
	for _, src := range defined {
		if src.ID != source {
			continue
		}
		if src.Disabled {
			return disabledError(source)
		}
		return s.mayReach(src)
	}
	return nil
}

// refuseSignal keeps the cause of a refusal for the source to say and starts the wait before the next try.
func (s *Service) refuseSignal(ctx context.Context, p ingest.PendingSignal, err error, now time.Time) {
	s.noteSignalRefused(ctx, p, err)
	s.signals.backOff(p.Source, now)
}

// signalMode is how the run of a signal is applied: the way the schedule of the source says (after review when it asks for it), at once otherwise.
func (s *Service) signalMode(ctx context.Context, source string) (mode, reason string) {
	defined, err := s.defined(ctx)
	if err != nil {
		return ingest.ApplyAutomatic, ""
	}
	for _, src := range defined {
		if src.ID == source && src.Schedule != nil && src.Schedule.Apply == "after_review" {
			return ingest.ApplyAfterConfirmation, ingest.ApplyReasonSchedule
		}
	}
	return ingest.ApplyAutomatic, ""
}

func (s *Service) signalWindow() time.Duration {
	if s.cfg.SignalWindow > 0 {
		return s.cfg.SignalWindow
	}
	return DefaultSignalWindow
}

// noteSignalRefused keeps the cause that refused the run of a mark in the record, for the source to say, and tells it when it is a new one (another code).
func (s *Service) noteSignalRefused(ctx context.Context, p ingest.PendingSignal, err error) {
	st, ok := s.cfg.Store.(SignalStore)
	if !ok {
		return
	}
	r := SignalRefusal{Code: string(kernel.CodeOf(err)), Reason: ingest.CauseText(err), At: s.cfg.Clock.Now()}
	changed, werr := st.NoteSignalRefusal(context.WithoutCancel(ctx), p.KG, p.Source, &r)
	if werr != nil {
		s.cfg.Log.Warn("praxium could not keep the cause that refused the run of a signal", slog.String("source", p.Source), slog.String("error", ingest.CauseText(werr)))
		return
	}
	if changed {
		s.cfg.Log.Warn("praxium did not start the run a signal asks for", slog.String("source", p.Source), slog.String("code", r.Code))
		if s.cfg.Signaled != nil {
			s.cfg.Signaled(SignalNote{Source: p.Source, KG: p.KG.String(), Ref: p.Ref, Refused: &r})
		}
	}
}

// signalOf is what a source with a webhook of the kind signal says of its signals.
func (s *Service) signalOf(ctx context.Context, src ingest.Source) (*SourceSignal, error) {
	has := false
	for _, w := range src.Webhooks {
		has = has || w.Kind == ingest.WebhookSignal
	}
	if !has {
		return nil, nil
	}
	out := &SourceSignal{}
	st, ok := s.cfg.Store.(SignalStore)
	if !ok {
		return out, nil
	}
	states, err := st.SignalStates(ctx, src.ID)
	if err != nil {
		return nil, err
	}
	for _, state := range states { // the oldest mark first; the refusal of the first KG that has one
		if state.Pending && !out.Pending {
			out.Pending, out.Since, out.Ref = true, state.Since, state.Ref
		}
		if out.Refused == nil {
			out.Refused = state.Refused
		}
	}
	if try, ok := s.signals.tryingOf(src.ID); ok && !out.Pending { // the mark is off for the moment a run is being made for it
		out.Pending, out.Since, out.Ref = true, try.since, try.ref
	}
	return out, nil
}
