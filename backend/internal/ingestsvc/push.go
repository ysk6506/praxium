package ingestsvc

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The runs that rows sent from outside make (REQ-123, REQ-224): an ingestion envelope, received by the entrance of the envelopes or by a
// webhook of the kind records, is read as the pages of its dataset (ingest.EnvelopeReader) and runs through the runner of any other run,
// with the same safeguards, the same counts and the same apply. The run takes its rows from the envelope and reaches no source, so the
// windows and the breaker of the source do not stop it and its failures do not count against the source.

// The codes of the pushes.
const (
	// CodePushClosed is an envelope for a source whose definition has not opened the push (push.enabled), by the entrance of the envelopes.
	CodePushClosed kernel.Code = "ingest_push_closed"
	// CodePushDataset is an envelope for a dataset the source does not have.
	CodePushDataset kernel.Code = "ingest_push_dataset_unknown"
	// CodeRowsLost is the end of a run whose rows are gone: they were in the memory of a server that went down before they were kept (a record
	// of runs that keeps them has them, ADR-0212). The run says so in its record, which the sender reads, and the rows are sent again.
	CodeRowsLost kernel.Code = "ingest_rows_lost"
	// CodeRowsNotKept is the refusal of a push or a refresh whose rows could not be written: nothing was accepted, and the sender sends again.
	CodeRowsNotKept kernel.Code = "ingest_rows_not_kept"
)

// The kinds of input a run keeps (RunInputs).
const (
	inputEnvelope = "envelope"
	inputRefresh  = "refresh"
)

// readVia is what a start reads by when it is not the reader of the source as it is: the rows of an envelope (reader), or the reader of the
// source narrowed by a function (wrap). reads says whether the run reads the source itself, so that its windows and its breaker apply.
type readVia struct {
	reads  bool
	reader ingest.PageReader
	wrap   func(ingest.PageReader) ingest.PageReader
	// input is what the run keeps so that a server that is restarted has it again: the kind of the input and its bytes (RunInputs).
	kind    string
	payload []byte
	// seqs are the places in the buffer of the events of a run of a stream (inputStream): they are given to the run when its input is kept.
	seqs []int64
}

// viaOfInput makes what a run reads by from the input it kept.
func viaOfInput(kind string, payload []byte) (*readVia, error) {
	switch kind {
	case inputEnvelope:
		var env ingest.Envelope
		if err := json.Unmarshal(payload, &env); err != nil {
			return nil, err
		}
		return &readVia{reader: ingest.EnvelopeReader{Envelope: env}}, nil
	case inputRefresh:
		var targets []ingest.RefreshTarget
		if err := json.Unmarshal(payload, &targets); err != nil {
			return nil, err
		}
		return refreshVia(targets), nil
	}
	return nil, kernel.Errorf(kernel.CodeInternal, "the kind of input %q is not one this server keeps", kind)
}

// refreshVia is what a refresh of the targets reads by: the reader of the source narrowed to the keys the targets name.
func refreshVia(targets []ingest.RefreshTarget) *readVia {
	return &readVia{reads: true, wrap: func(r ingest.PageReader) ingest.PageReader { return ingest.NewKeyFilter(r, targets) }, kind: inputRefresh}
}

// keepInput writes the rows of a run to the record of runs, which a server that takes the run over reads them from. A record that keeps none
// (RunInputs) leaves them in memory.
func (s *Service) keepInput(ctx context.Context, no int64, via *readVia) error {
	if via != nil && via.kind == inputStream {
		buf, err := s.buffer()
		if err != nil {
			return err
		}
		return buf.KeepStreamRun(ctx, no, via.seqs)
	}
	inputs, ok := s.cfg.Store.(RunInputs)
	if !ok || via == nil || via.kind == "" {
		return nil
	}
	return inputs.SaveRunInput(ctx, no, via.kind, via.payload)
}

// loadVia reads what a run that was taken over reads by from the record of runs; lostRows when the record has none of it.
func (s *Service) loadVia(ctx context.Context, no int64) (*readVia, error) {
	if buf, err := s.buffer(); err == nil {
		events, err := buf.ReadStreamRun(ctx, no)
		if err == nil {
			return &readVia{reader: ingest.NewEventReader(events), kind: inputStream}, nil
		}
		if kernel.CodeOf(err) != kernel.CodeNotFound {
			return nil, err
		}
	}
	inputs, ok := s.cfg.Store.(RunInputs)
	if !ok {
		return nil, lostRows{}
	}
	kind, payload, err := inputs.ReadRunInput(ctx, no)
	if kernel.CodeOf(err) == kernel.CodeNotFound {
		return nil, lostRows{}
	}
	if err != nil {
		return nil, err
	}
	via, err := viaOfInput(kind, payload)
	if err != nil {
		return nil, lostRows{}
	}
	via.kind, via.payload = kind, payload
	return via, nil
}

// dropInput deletes the rows a run kept, once it is over; a failure is only said, since the rows go with the run in the end.
func (s *Service) dropInput(no int64) {
	inputs, ok := s.cfg.Store.(RunInputs)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := inputs.DropRunInput(ctx, no); err != nil {
		s.cfg.Log.Warn("praxium could not delete the rows a run kept", slog.Int64("run", no), slog.String("error", err.Error()))
	}
}

// reaches says whether the run reads the source itself (no via, or one that still reaches it): the source then has to be one the server may
// reach, and its breaker counts the run.
func (v *readVia) reaches() bool { return v == nil || v.reads }

// readerOf is the reader of the run: the source's own for a start that has no readVia.
func (v *readVia) readerOf(setup Setup, source string) (ingest.PageReader, error) {
	if v == nil {
		return setup.Reader(source)
	}
	if v.reader != nil {
		return v.reader, nil
	}
	r, err := setup.Reader(source)
	if err != nil {
		return nil, err
	}
	return v.wrap(r), nil
}

// lostRows is the error of a run that was taken over after its rows were gone: a run of an envelope or of a refresh has its rows kept in the
// record of runs before it is accepted (ADR-0212), so this is a run that was opened and whose server went down before they were written, or
// one made over a record that keeps none. It ends as failed and transient, with the code CodeRowsLost and a reason that says what to do, so
// that the sender who reads the state of the run sends again, which the ledger of the events lets through for a run that did not succeed.
type lostRows struct{}

func (lostRows) Error() string {
	return "the rows of this run were sent with it or chosen by it, and the server that held them is gone: send them again"
}
func (lostRows) EndClass() ingest.EndClass { return ingest.EndTransient }

// ofMemoryTrigger says whether a run was started with rows that only its server had.
func ofMemoryTrigger(trigger string) bool {
	return trigger == ingest.TriggerPush || trigger == ingest.TriggerRefresh || trigger == ingest.TriggerStream
}

// pushLedger remembers the ids of the events that were received, for the window of the source (REQ-224): an event sent again in the window
// is received once. It is in memory, as the breaker is; the keys and the hashes of the contents keep a record that is sent again from
// changing anything once the window is over or a server was restarted.
type pushLedger struct {
	mu   sync.Mutex
	seen map[string]pushSeen
}

type pushSeen struct {
	at  time.Time
	run RunID
}

func newPushLedger() *pushLedger { return &pushLedger{seen: map[string]pushSeen{}} }

// claim records the event for the run being opened, and says false with the earlier run when the event was received inside the window and
// did not come to nothing (over says whether the run ended as failed, canceled or discarded, which lets the same event in again).
func (l *pushLedger) claim(key string, now time.Time, window time.Duration, over func(RunID) bool) (RunID, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, e := range l.seen {
		if now.Sub(e.at) >= window {
			delete(l.seen, k)
		}
	}
	if e, ok := l.seen[key]; ok && e.run != 0 && !over(e.run) {
		return e.run, false
	} else if ok && e.run == 0 {
		return 0, false // another call of the same event is being opened
	}
	l.seen[key] = pushSeen{at: now}
	return 0, true
}

func (l *pushLedger) keep(key string, run RunID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.seen[key]; ok {
		e.run = run
		l.seen[key] = e
	}
}

func (l *pushLedger) forget(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.seen, key)
}

// What the entrances of the envelopes and of the refreshes (the REST API) say of what they take, as the service has it: they depend on the
// service and not on the definitions of the flow.
type (
	// Envelope is the ingestion envelope (REQ-123).
	Envelope = ingest.Envelope
	// RefreshTarget is the records of one dataset a refresh reads again (REQ-225).
	RefreshTarget = ingest.RefreshTarget
)

const (
	// MaxEnvelopeBytes is the most bytes of an envelope the entrance reads.
	MaxEnvelopeBytes = ingest.MaxEnvelopeBytes
	// EnvelopeVersion is the version of the envelope this server reads.
	EnvelopeVersion = ingest.EnvelopeVersion
	// MaxRefreshKeys is the most keys one refresh or one mask names.
	MaxRefreshKeys = ingest.MaxRefreshKeys
)

// ParseEnvelope reads an envelope of at most limit bytes (MaxEnvelopeBytes when the limit is not given) and checks its form.
func ParseEnvelope(r io.Reader, limit int64) (Envelope, error) { return ingest.ParseEnvelope(r, limit) }

// PushResult is what a push came to: the run that reads the envelope, whether the event was one that was received before (then Run is the
// run it made), and how many records the envelope held and how many of them the flow does not take (the kind deleted).
type PushResult struct {
	Run       RunID
	Duplicate bool
	Records   int
	Rejected  int
}

// Push receives an envelope for a source of a KG: the event is remembered (its id is the event given, or else the capture_id of the
// envelope), and a run reads the records of the envelope as the pages of its dataset. The source must have opened the push in its definition
// (push.enabled), unless a webhook of its own took the call (viaWebhook: the webhook is the definition that opens it). A source that has a run
// that is not over is refused with ingest.CodeRunOpen and nothing is remembered: the sender sends again.
func (s *Service) Push(ctx context.Context, kg string, env ingest.Envelope, event string, viaWebhook bool) (PushResult, error) {
	if err := s.open(); err != nil {
		return PushResult{}, err
	}
	if err := env.Check(); err != nil {
		return PushResult{}, err
	}
	if event == "" {
		event = env.CaptureID
	}
	src, err := s.pushSource(ctx, env, viaWebhook)
	if err != nil {
		return PushResult{}, err
	}
	res := PushResult{Records: len(env.Records), Rejected: env.Deleted()}
	window := pushWindow(src)
	key := kg + "\x00" + env.SourceID + "\x00" + event
	over := func(no RunID) bool {
		rec, err := s.cfg.Store.ReadRun(ctx, no)
		return err == nil && (rec.Stage == ingest.RunFailed || rec.Stage == ingest.RunCanceled || rec.Stage == ingest.RunDiscarded)
	}
	if prev, fresh := s.pushes.claim(key, s.cfg.Clock.Now(), window, over); !fresh {
		res.Run, res.Duplicate = prev, true
		return res, nil
	}
	payload, err := json.Marshal(env)
	if err != nil {
		s.pushes.forget(key)
		return PushResult{}, kernel.Wrap(kernel.CodeInternal, err, "the envelope cannot be kept")
	}
	no, err := s.startRun(ctx, runStart{kg: kg, source: env.SourceID, mode: ingest.ApplyAutomatic, trigger: ingest.TriggerPush,
		via: &readVia{reader: ingest.EnvelopeReader{Envelope: env}, kind: inputEnvelope, payload: payload}})
	if err != nil {
		s.pushes.forget(key)
		return PushResult{}, err
	}
	s.pushes.keep(key, no)
	res.Run = no
	s.cfg.Log.Info("praxium received an envelope", slog.Int64("run", no), slog.String("source", env.SourceID), slog.String("dataset", env.DatasetID), slog.Int("records", res.Records))
	return res, nil
}

// pushWindow is the time the id of an event of the source is remembered.
func pushWindow(src ingest.Source) time.Duration {
	if src.Push == nil {
		return ingest.DefaultDedupeWindow
	}
	return src.Push.Window()
}

// pushSource finds the source of an envelope in the definitions and checks it takes the push.
func (s *Service) pushSource(ctx context.Context, env ingest.Envelope, viaWebhook bool) (ingest.Source, error) {
	defined, err := s.defined(ctx)
	if err != nil {
		return ingest.Source{}, err
	}
	for _, src := range defined {
		if src.ID != env.SourceID {
			continue
		}
		switch {
		case src.Disabled:
			return src, kernel.Errorf(CodeSourceDisabled, "the source %q is disabled in its definition; it takes no envelope", src.ID)
		case !viaWebhook && (src.Push == nil || !src.Push.Enabled):
			return src, kernel.Errorf(CodePushClosed, "the source %q has not opened the push: its definition says push.enabled to take envelopes", src.ID)
		}
		for _, d := range src.Datasets {
			if d.ID == env.DatasetID {
				return src, nil
			}
		}
		return src, kernel.Errorf(CodePushDataset, "the source %q has no dataset %q", src.ID, env.DatasetID)
	}
	return ingest.Source{}, kernel.Errorf(kernel.CodeNotFound, "the definitions have no source %q with a mapping", env.SourceID)
}

// unwatchedTrigger says whether a run was started by something no person watches (a schedule, a push, a stream): a safeguard that stops it holds it
// for its review instead of ending it.
func unwatchedTrigger(trigger string) bool {
	return trigger == ingest.TriggerSchedule || trigger == ingest.TriggerPush || trigger == ingest.TriggerStream || trigger == ingest.TriggerWebhookSignal
}

// keepVia keeps what a run of an envelope or of a refresh reads by, for as long as the run is not over, and lets go of what runs that are
// over kept.
func (s *Service) keepVia(ctx context.Context, no int64, via *readVia) {
	if via == nil {
		return
	}
	s.mu.Lock()
	kept := make([]int64, 0, len(s.kept))
	for k := range s.kept {
		kept = append(kept, k)
	}
	s.kept[no] = via
	s.mu.Unlock()
	for _, k := range kept {
		if rec, err := s.cfg.Store.ReadRun(ctx, k); err == nil && StageOver(string(rec.Stage)) {
			s.dropVia(k)
		}
	}
}

func (s *Service) viaOf(no int64) *readVia {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.kept[no]
}

func (s *Service) dropVia(no int64) {
	s.mu.Lock()
	delete(s.kept, no)
	s.mu.Unlock()
}

// finishVia lets go of what a run that is over read by: in memory, and what the record of runs kept of its rows.
func (s *Service) finishVia(no int64) {
	s.dropVia(no)
	s.dropInput(no)
}

// Refresh reads some records of a source again, and only those, and applies them through the runner as any run is (REQ-225): the reader
// of the source is narrowed to the keys the targets name (ingest.KeyFilter), so the run is within the windows and the breaker of the source,
// its rows are what was seen and it makes no deletion. The run is the operation: its record says how it came out. A source that has a run
// that is not over is refused with ingest.CodeRunOpen.
func (s *Service) Refresh(ctx context.Context, kg, source string, targets []ingest.RefreshTarget, accept []string) (RunID, error) {
	if err := s.open(); err != nil {
		return 0, err
	}
	defined, err := s.defined(ctx)
	if err != nil {
		return 0, err
	}
	var src *ingest.Source
	for i := range defined {
		if defined[i].ID == source {
			src = &defined[i]
		}
	}
	if src == nil {
		return 0, kernel.Errorf(kernel.CodeNotFound, "the definitions have no source %q with a mapping", source)
	}
	if err := ingest.CheckRefresh(*src, targets); err != nil {
		return 0, err
	}
	via := refreshVia(targets)
	if via.payload, err = json.Marshal(targets); err != nil {
		return 0, kernel.Wrap(kernel.CodeInternal, err, "the targets of the refresh cannot be kept")
	}
	return s.startRun(ctx, runStart{kg: kg, source: source, accept: accept, mode: ingest.ApplyAutomatic, trigger: ingest.TriggerRefresh, via: via})
}

// RawMasker is a Store that can take the content out of raw records (pgingest.Store).
type RawMasker interface {
	MaskRawRecords(ctx context.Context, kg graph.KGID, source, dataset string, keys []string) (int64, error)
}

// CodeMaskUnsupported is a mask asked of a server whose store cannot do it.
const CodeMaskUnsupported kernel.Code = "ingest_mask_unsupported"

// MaskRaw takes the content out of the raw records of a source of a KG that the keys name (REQ-238): what stays of a record is its place and
// its hash, so a run that reads the same row finds the same input and treats the values as taken out. It is an operation of an
// administrator, and the caller writes it in the audit log with its reason. A source that has a run that is not over is refused with
// ingest.CodeRunOpen: the run compares its rows with these records. It says how many records were masked.
func (s *Service) MaskRaw(ctx context.Context, kg, source, dataset string, keys []string) (int64, error) {
	if err := s.open(); err != nil {
		return 0, err
	}
	masker, ok := s.cfg.Store.(RawMasker)
	if !ok {
		return 0, kernel.Errorf(CodeMaskUnsupported, "the record of runs of this server cannot take the content out of raw records")
	}
	if len(keys) == 0 || len(keys) > ingest.MaxRefreshKeys {
		return 0, kernel.Errorf(kernel.CodeInvalidValue, "masking names from 1 to %d records, not %d", ingest.MaxRefreshKeys, len(keys))
	}
	found, err := s.cfg.KGs.GetKG(ctx, kg)
	if err != nil {
		return 0, err
	}
	id := found.ID
	open, err := s.cfg.Store.ListRuns(ctx, ingest.RunFilter{KG: id, Source: source, Stages: openStages(), Limit: 1})
	if err != nil {
		return 0, err
	}
	if len(open) > 0 {
		return 0, &OpenRunError{Existing: open[0].No, err: kernel.Errorf(ingest.CodeRunOpen, "the source %q has a run that is not over", source)}
	}
	return masker.MaskRawRecords(ctx, id, source, dataset, keys)
}

// WebhookRecords is the service as the entrance of the webhooks of the kind records needs it (hookin.RecordSink): the envelope goes the
// way of the one the REST API takes, into the KG main, and the webhook is the definition that opens the push of the source.
type WebhookRecords struct{ Service *Service }

// Receive takes the envelope of a webhook; it answers the run and whether the event came before (it is the hookin.RecordSink).
func (w WebhookRecords) Receive(ctx context.Context, _ string, env ingest.Envelope, event string) (int64, bool, error) {
	res, err := w.Service.Push(ctx, "main", env, event, true)
	return res.Run, res.Duplicate, err
}

// rowsNotKept ends a run whose rows could not be written, as failed with CodeRowsNotKept, and gives the error the sender is answered with: the push
// is not accepted, and the run does not stay open (a source with a run that is not over refuses the next push).
func (s *Service) rowsNotKept(ctx context.Context, lease ingest.RunLease, j *job, cause error) error {
	_ = j.setup.Close()
	end := ingest.RunEnd{Stage: ingest.RunFailed, Class: ingest.EndTransient, Code: string(CodeRowsNotKept),
		Reason: "the rows of the run could not be written to the database: send them again", Cause: ingest.CauseText(cause)}
	if err := s.cfg.Store.EndRunEmptied(ctx, lease, end); err != nil {
		s.cfg.Log.Warn("praxium could not end a run whose rows were not kept", slog.Int64("run", lease.No), slog.String("cause", ingest.CauseText(err)))
	}
	s.cfg.Log.Warn("praxium did not accept the rows of a run: they could not be written", slog.Int64("run", lease.No), slog.String("cause", ingest.CauseText(cause)))
	return kernel.Wrap(CodeRowsNotKept, cause, "the rows were not accepted: they could not be written to the database; send them again")
}
