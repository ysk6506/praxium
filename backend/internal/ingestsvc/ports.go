package ingestsvc

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Store is the record of runs: the ports of the runner, and what the service asks besides (adapter.pgingest's Store).
//
// OpenRunAsked opens a run as OpenRun does and keeps the safeguards the person accepted with it. AskCancel keeps that a person asked to
// cancel a run, so that every server sees it, and CancelAsked reads it. RunsToTakeOver lists the runs that are not over and that the owner
// may take over now (AcquireRun's rule). ReadRun and ListRuns read runs as a reader sees them. PutSource puts a source to a KG and gives
// its number there, and SourcesOf gives the number of every source of a KG by its id (a source is put to the KG when a start begins, so it says nothing of what was
// collected); AppliedSources gives the ids of the sources a run of which has been applied to the KG (ADR-0218). KeepGuard keeps the reasons of the safeguards of a
// run they let go on (ADR-0154), and ReadSourceProblems reads a page of the problems the records of a source of a KG have now. KeepRunSet
// keeps the definition set a run that is taken over reads by now (ADR-0162). ConfirmReview takes a run that waits for its review back to
// computing for the owner, keeping the definition set it takes (ADR-0260), and ReviewsOlderThan lists the runs that waited longer than a time (ADR-0183).
type Store interface {
	ingest.FlowStore
	ingest.GuardKeeper
	ingest.ReviewKeeper
	ReadSourceProblems(ctx context.Context, kg graph.KGID, source string, q ingest.ProblemQuery) (ingest.ProblemPage, error)
	ReadRawRecords(ctx context.Context, kg graph.KGID, source string, q ingest.RawRecordQuery) (ingest.RawRecordPage, error)
	OpenRunAsked(ctx context.Context, open ingest.RunOpen, accept []string) (ingest.RunLease, error)
	AskCancel(ctx context.Context, no int64) error
	CancelAsked(ctx context.Context, no int64) (bool, error)
	RunsToTakeOver(ctx context.Context, owner string) ([]int64, error)
	ReadRun(ctx context.Context, no int64) (ingest.RunRecord, error)
	ListRuns(ctx context.Context, f ingest.RunFilter) ([]ingest.RunRecord, error)
	PutSource(ctx context.Context, kg graph.KGID, source string, datasets []string) (int64, error)
	SourcesOf(ctx context.Context, kg graph.KGID) (map[string]int64, error)
	AppliedSources(ctx context.Context, kg graph.KGID) (map[string]bool, error)
	// UpgradePending says whether the KG has still to be computed whole because it was upgraded (ADR-0266 decision 6).
	UpgradePending(ctx context.Context, kg graph.KGID) (bool, error)
	KeepRunSet(ctx context.Context, l ingest.RunLease, no int64, set kernel.Hash) error
	ConfirmReview(ctx context.Context, no int64, owner string, term time.Duration, set kernel.Hash, kept ingest.RunSet) (ingest.RunLease, error)
	ReviewsOlderThan(ctx context.Context, wait time.Duration) ([]int64, error)
}

// RunInputs is what a record of runs may also do: keep the rows of a run that an envelope or a refresh started beside the run (ADR-0212), so that a
// server that is restarted still has them and the push is answered only after they are written. A record that does not (the tests that make the
// parts alone) leaves them in the memory of the server, which a restart loses; that run then ends as failed with CodeRowsLost.
type RunInputs interface {
	SaveRunInput(ctx context.Context, no int64, kind string, payload []byte) error
	ReadRunInput(ctx context.Context, no int64) (kind string, payload []byte, err error)
	DropRunInput(ctx context.Context, no int64) error
}

// KGs is the store of the KGs with its staged apply (adapter.pgstore's Store).
type KGs interface {
	graph.Store
	graph.StagedApplier
}

// Sources gives what one run reads by, as the definitions, the secrets and the model are when it starts (ADR-0133): each run begins its
// own, and closes it when it ends.
type Sources interface {
	Begin(ctx context.Context) (Setup, error)
}

// Setup is what one run reads by. Plans are the plans of every mapping of the definitions, compiled together for the new flow (the
// computation of a source reads the records of the others, D3); Registry is the model they were compiled with; Reader is the reader of a
// source for this run (one for each source, as it holds the limits of the whole run). An error of Begin or Reader may say the class a run
// it keeps from going on ends with (ClassOf).
type Setup interface {
	Plans() []*ingest.Plan
	Registry() *model.Registry
	Reader(sourceID string) (ingest.PageReader, error)
	Close() error
}

// ExceptionSetup is a Setup that also gives the decisions of people about pairs of objects (ADR-0242 decision 3), which the identification of the run reads: a pair that is
// one thing joins two keys, a pair that is two things keeps a record from holding both. They are not part of the definition set of the sources, so a change of them starts no run.
type ExceptionSetup interface {
	Setup
	Exceptions() []ingest.IdentityException
}

// Definitions is the definition set of the definition store that a run reads by (ADR-0156): its number D-n and its effective hash (the
// content hash of the set with the standard model of the build as the baseline, ADR-0142 decision 2).
type Definitions struct {
	No   int64
	Hash kernel.Hash
}

// HeldSources are Sources whose setups are of one definition set each, which a KG can be brought to (ADR-0156): a server's, whose runs
// take the set the server holds when they start. The service opens a run with the set of its setup, asks the lease of the KG with its
// effective hash (so that the KG writes with that set while the run applies, ADR-0142 decision 11), and brings the KG to it before the run
// is opened and when the lease is refused for the definitions. Sources that are not HeldSources hold no set: their runs keep none, their
// lease asks for none, and no KG is brought.
type HeldSources interface {
	Sources
	// DefinitionsOf is the definition set of a setup these sources gave.
	DefinitionsOf(setup Setup) Definitions
	// Bring brings the KG to the set of the setup when that set is ahead of the one the KG writes with, and does nothing when it is the
	// same. The error says why it did not: graph.CodeLeaseHeld when it cannot yet (another holds the lease of the KG),
	// ingest.CodeKGDefinitionsAhead when the KG writes with a set ahead of the setup's, and ingest.CodeKGDefinitionsNotMoved (or an error
	// of the store) when the KG cannot be brought.
	Bring(ctx context.Context, setup Setup, kg graph.KGID) error
}

// HeldSetReader is what HeldSources can add: the definition set the sources hold now, read as the setup of a run reads it, without opening a run. The read of a run
// that waits for a person asks it what its confirm would take (ADR-0260), the same set Confirm takes from the setup it opens.
type HeldSetReader interface {
	HeldSet(ctx context.Context) (Definitions, error)
}

// Config is what the service is made of.
type Config struct {
	Store   Store
	KGs     KGs
	Sources Sources
	// Registry is the model the reports of the runs name the types by (the model the server serves).
	Registry *model.Registry
	// DefinitionSet gives the effective hash of the definition set the server holds, which a KG the service makes is made with: the
	// store makes a KG only from the model of its set (ADR-0145, ADR-0152). A run of HeldSources makes the KG with
	// that set instead (ADR-0156). Nil, with sources that hold none, makes it with the hash of the model of the run, the hash of a set
	// with no items.
	DefinitionSet func() kernel.Hash
	// Keys is the key provider the contents of the KGs are hashed with. KeysFor, when it is given, is asked for it for each run, by its KG, and
	// Keys is not read: the key a KG is hashed with is a fact of the KG (graph.HashKeyKeeper, ADR-0244), so it is read when a run starts and not once
	// for the service. One of the two is needed.
	Keys    graph.KeyProvider
	KeysFor func(ctx context.Context, kg graph.KGID) (graph.KeyProvider, error)
	Clock   kernel.Clock
	IDs     kernel.IDGenerator
	// Owner is the name the server holds runs as (-instance-name): a server that starts again with the same name takes its runs over at
	// once, and another waits until their lease has run out.
	Owner string
	// Guards gives the guard of a run from the safeguards its start accepted (ADR-0134, D5); nil gives none, and no run is stopped before
	// its apply.
	Guards func(accept []string) ingest.Guard
	// FirstApply holds the first run of a source that a high-risk definition set reaches for its review (REQ-220, REQ-418, ADR-0195); nil holds none.
	FirstApply FirstApplies
	// Hold says whether an operator put a source on hold (REQ-217): a source on hold starts no run, whatever its definition says. It is asked at every
	// start, so it must be quick; nil holds no source.
	Hold func(source string) (held bool)
	// KGBusy says whether an administrator is working on a KG so that no run may be written into it: BusyRekey while a move to a new hash key goes on, BusyDeleting while
	// the KG is deleted, empty otherwise. It is asked at every start, so it must be quick; nil says empty.
	KGBusy func(ctx context.Context, kg graph.KGID) (reason string, err error)
	// Log is told what happens to the runs; nil tells nobody.
	Log *slog.Logger
	// Ended is called when a run this service drove has come out of the runner, with the KG of the run, before Done. It is for work that
	// follows an apply and may not fail it, as the copy of the KG into a graph of another store does (ADR-0172); it keeps its own
	// failures. It runs on the goroutine of the run, so it holds the place of the run while it works; nil does nothing.
	Ended func(ctx context.Context, no int64, kg graph.KGID, res ingest.FlowResult)
	// Changed is told when a run this service drove came to a state that someone waits for: it ended as succeeded, failed or canceled, or it
	// waits for a confirmation (REQ-538). It is for the events of the server; it runs on the goroutine that reports the run, may not fail the
	// run and keeps its own failures. Nil tells nobody.
	Changed func(RunChange)
	// Note is told how a run stands while it works: that it started, each stage it comes to and how many rows the receiving has taken in (ADR-0224). The runs of
	// a stream tell nothing here (a run of a stream is made every few seconds; what it changed is told by the event of the objects). It runs on the goroutine of the
	// run and must be quick. Nil tells nobody.
	Note func(RunNote)
	// Sealed is told when a KG that a run of this service wrote sealed a version (ADR-0224); it runs on the goroutine of the run and must be quick. Nil tells nobody.
	Sealed func(graph.Version)
	// Done is told how each run that this service drove came out of the runner (nil tells nobody). The tests wait on it.
	Done func(no int64, res ingest.FlowResult, err error)
	// Poll is how often the service reads whether a cancel was asked for a run it drives (0 is DefaultPoll).
	Poll time.Duration
	// ScheduleTick is how often the service looks for the sources whose schedule says a run is due (0 starts none: the server
	// does not run sources by itself), and ScheduleKG the KG the runs of schedules write (empty is main).
	ScheduleTick time.Duration
	// RetakeTick is how often the service takes the runs that were left where they are over again (0 does not: the server takes them over when it starts).
	RetakeTick time.Duration
	// StreamTick is how often the service looks for sources whose gathered events are due to be applied (0 applies none by itself: FlushStream
	// does it), StreamBatch how many events one run applies at the most (0 is DefaultStreamBatch), StreamWait how long the oldest gathered event waits
	// for more before its run is started (0 is DefaultStreamWait), and StreamBuffer how many events the service holds for all sources before it
	// refuses more (0 is DefaultStreamBuffer).
	StreamTick   time.Duration
	StreamBatch  int
	StreamWait   time.Duration
	StreamBuffer int
	// StreamSourceBuffer is how many events one source may have gathered before more of it are refused (0 is DefaultStreamSourceBuffer), StreamDedupe how
	// long the id of an applied event is remembered (0 is DefaultStreamDedupe) and StreamAttempts how many runs may fail with the same events before they are
	// dropped (0 is DefaultStreamAttempts). The events are kept in the record of runs (ingest.StreamBuffer).
	StreamSourceBuffer int
	StreamDedupe       time.Duration
	StreamAttempts     int
	// StreamRun is how long the open run of a stream stays open (0 is DefaultStreamRun) and StreamRunChunks how many chunks it takes before it is closed (0 is
	// DefaultStreamRunChunks): a run of events that succeeded is taken into it and is not told as a run (ADR-0228). A record of runs that cannot keep open
	// runs (ingest.StreamRuns) tells every run of events as a run.
	StreamRun       time.Duration
	StreamRunChunks int
	// Chunk is told when a run of events was taken into the open run of its source, with what it changed (no number: the run is gone). It is for the events of
	// the KG; it runs on the goroutine that reports the run and keeps its own failures. Nil tells nobody.
	Chunk func(RunChange)
	// StreamStats is told the counts of every minute of a stream that is over (StreamStat). It runs on the goroutine of the tick of the streams and keeps its
	// own failures. Nil tells nobody.
	StreamStats func(StreamStat)
	// KafkaStatus says how the consumer of a source of the kafka adapter is (ADR-0231); false for a source that has none. Nil for a server that reads none.
	KafkaStatus func(source string) (ingest.KafkaStatus, bool)
	ScheduleKG  string
	// SignalTick is how often the service looks for the signals of the receiving webhooks that wait for a run (0 looks only when a signal comes in the test that calls AnswerSignals),
	// SignalWindow how long after the start of the last run of a source the run of a signal may start (0 is DefaultSignalWindow), and Signaled is told the run a signal started and
	// the cause that refused it (for the audit); it runs on the goroutine of the look, must be quick and keeps its own failures. Nil tells nobody.
	SignalTick, SignalWindow time.Duration
	Signaled                 func(SignalNote)
	// ReviewLimit is how long a run waits for its review before it ends as canceled (0 is DefaultReviewLimit), and ReviewSweep how often the
	// service looks for runs that waited too long (0 is DefaultReviewSweep).
	ReviewLimit, ReviewSweep time.Duration
	// Wait, Sizes and Pages are given to the runner as they are (zero values are the runner's defaults).
	Wait  ingest.FlowWait
	Sizes ingest.FlowSizes
	Pages ingest.PageOptions
	// Spool is where the receiving of a run keeps the sorted pieces of the derived datasets (nil: the memory, which is for small sources and tests).
	Spool ingest.SpoolFiles
}

// The rules of the service.
const (
	// MaxRunning is how many runs a server drives at once (D9). A start beyond it opens the run, which waits for a place.
	MaxRunning = 4
	// RunTerm is how long the lease of a run lasts (ingestion-at-scale.md 4): the runner renews it as it goes, and a run that waits for a
	// place has it renewed by the service.
	RunTerm = 60 * time.Second
	// DefaultPoll is how often the service reads whether a cancel was asked for a run it drives, and renews the lease of a run that waits.
	DefaultPoll = 5 * time.Second
	// DefaultReviewLimit is how long a run waits for its review (ADR-0183, REQ-416), and DefaultReviewSweep how often the service looks.
	DefaultReviewLimit = time.Hour
	DefaultReviewSweep = 30 * time.Second
	// DefaultScheduleTick is the tick a server looks for due schedules with, and SchedulePause how many runs of a schedule in a row that come
	// to nothing (canceled or failed) pause it until a person starts a run of the source.
	DefaultScheduleTick = time.Minute
	SchedulePause       = 3
	// DefaultRetakeTick is the tick a server takes left runs over again with (ADR-0238).
	DefaultRetakeTick = 5 * time.Minute
	// Semantic is the semantic version of the engine the service applies with.
	Semantic = 1
)

// check says whether the configuration has what the service needs.
func (c Config) check() error {
	if c.Store == nil || c.KGs == nil || c.Sources == nil || c.Registry == nil || (c.Keys == nil && c.KeysFor == nil) || c.Clock == nil || c.IDs == nil {
		return kernel.Errorf(kernel.CodeInvalidValue, "the service of the runs needs the record of runs, the store of the KGs, the sources, a model, a key provider, a clock and ids")
	}
	if c.Owner == "" {
		return kernel.Errorf(kernel.CodeInvalidValue, "the service of the runs needs the name the server holds runs as")
	}
	return nil
}

// ClassOf is the class a run that an error kept from going on ends with: the one the error says (an error of the assembly of a run says
// it with an EndClass method), else the runner's class of it.
func ClassOf(err error) ingest.EndClass {
	var c interface{ EndClass() ingest.EndClass }
	if errors.As(err, &c) {
		return c.EndClass()
	}
	class, _ := ingest.ClassifyRunError(err)
	return class
}

// FirstApplies is what the service asks of the record of the sets that were merged with a high grade: does the source wait for the review of its first run
// with such a set, and the end of that wait when a person confirmed a run of it. A run that is held waits in the record like any run applied after confirmation.
type FirstApplies interface {
	FirstApplyPending(ctx context.Context, source string) (grade string, pending bool, err error)
	ConfirmFirstApply(ctx context.Context, source, by string, at time.Time) error
}

// RunChange is a run that came to a state someone waits for: the run, the KG and the source it is of, how it ended (End.Stage is empty
// while it waits for a confirmation, and Left says so), and where its apply took the KG (Applied) with what it changed (Report).
type RunChange struct {
	Run     int64
	KG      graph.KGID
	Source  string
	End     ingest.RunEnd
	Left    string
	Applied ingest.AppliedRange
	Report  ingest.RunReport
	// Started and Ended are the time of the run as its record keeps them (Ended is zero while the run waits for a confirmation), Set the number of the
	// definition set it took, Guard the reasons of the safeguards its record keeps and Times how long its steps took: what the signals of a run are made of (ADR-0203).
	Started, Ended time.Time
	Set            int64
	Guard          []ingest.GuardReason
	Times          []ingest.ReportTime
	// Stream is how long the events of a run of a stream waited between being taken in and the end of the run (nil for any other run, and for one that did not
	// succeed): the lag of the stream (ADR-0227).
	Stream *ingest.StreamLag
	// Chunks is how many chunks the run holds when it is the open run of a stream, closed (ADR-0228): their changes were told one by one as they were taken in,
	// so the run does not tell them again. It is 0 for any other run.
	Chunks int
}
