package ingest

import (
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What a reader of the record of runs is given (ADR-0134): the run as a person sees it, without the server that holds it and its lease,
// which are the business of the servers alone. The service of the runs (core.ingestsvc) reads it through its own port; the record of
// runs (adapter.pgingest) fills it.

// RunRecord is a run as the record says it: what it is of, where it stands, how it ended, what the person asked of it and what its steps
// counted.
type RunRecord struct {
	No        int64
	KG        graph.KGID
	Source    string
	Kind      string
	Trigger   string
	ApplyMode string
	Stage     RunStage
	StartedAt time.Time
	UpdatedAt time.Time
	// EndedAt is zero while the run is not over.
	EndedAt time.Time
	// EndClass, EndCode and EndReason are how a run that ended came to its end (the class only for a failure).
	EndClass  EndClass
	EndCode   string
	EndReason string
	// EndCause is the cause the run failed with (RunEnd.Cause); empty for a run that did not fail or that ended before the cause was kept.
	EndCause string
	// Accept are the safeguards the person accepted when the run was started, sorted.
	Accept []string
	// CancelAskedAt is when a person asked to cancel the run; zero when no one did.
	CancelAskedAt time.Time
	Totals        RunTotals
	// SetNo and SetHash are the number D-n and the effective hash of the definition set the run took when it was opened (ADR-0156);
	// a zero SetHash is a run that keeps none (opened before the runs kept them, or by a caller that holds no set).
	SetNo   int64
	SetHash kernel.Hash
}

// RunFilter picks the runs a list gives, newest first. A zero KG is every KG, an empty Source every source and no Stages every stage;
// Before is the number of the run a page goes on from (only runs with a smaller number), 0 for the first page; Limit is how many a page
// holds at most.
type RunFilter struct {
	KG     graph.KGID
	Source string
	Stages []RunStage
	Before int64
	Limit  int
}

// PendingSignal is the mark that a source changed, which a receiving webhook of the kind signal put on it in a KG and no run has answered yet (ADR-0256 decision 3): the time of
// the first signal.
type PendingSignal struct {
	KG     graph.KGID
	Source string
	Since  time.Time
	// Ref is where the first signal came from: the webhook and the Webhook-Id of its message ("<webhook>/<message>", the webhook alone for a message with no id).
	Ref string
}

// SignalRefusal is why the run of a signal was not started the last time: the code of the refusal and its words (taken out of the shapes of a secret), and when.
type SignalRefusal struct {
	Code   string
	Reason string
	At     time.Time
}

// SignalState is what the record keeps of the signals of a source in one KG: whether a mark waits, since when and from where, and the cause that refused its run the last time.
type SignalState struct {
	KG      graph.KGID
	Pending bool
	Since   time.Time
	Ref     string
	Refused *SignalRefusal
}

// MaxRunListLimit is the most runs one page of a list holds; a larger or smaller limit is this one.
const MaxRunListLimit = 100

// PageLimit is the limit a page is read with: Limit, or MaxRunListLimit when Limit is not between 1 and it.
func (f RunFilter) PageLimit() int {
	if f.Limit < 1 || f.Limit > MaxRunListLimit {
		return MaxRunListLimit
	}
	return f.Limit
}
