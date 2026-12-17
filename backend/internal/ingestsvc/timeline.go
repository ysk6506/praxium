package ingestsvc

import (
	"fmt"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The timeline of a source (REQ-185, data-observability.md 9.4): one event for each run of the source, newest first, made from the record
// of the run alone, by a template of codes and numbers (never a value of the source). The kinds are a closed list.

// The kinds of the events of the timeline of a source, and their severities.
const (
	EventSyncRunning       = "sync_running"
	EventSyncSucceeded     = "sync_succeeded"
	EventSyncFailed        = "sync_failed"
	EventSyncWaiting       = "sync_waiting_confirmation"
	EventSyncCanceled      = "sync_canceled"
	EventSyncDiscarded     = "sync_discarded"
	EventGuardBlocked      = "guard_blocked"
	SeverityInfo           = "info"
	SeverityWarning        = "warning"
	SeverityError          = "error"
	TimelineKindSource     = "source"
	TimelineRefKindSyncRun = "sync-run"
	timelineChangeAdded    = ingest.DiffAdded
	timelineChangeChanged  = ingest.DiffChanged
	timelineChangeRetired  = ingest.DiffRetired
)

// EventKinds lists the kinds of the events of a timeline.
func EventKinds() []string {
	return []string{EventSyncRunning, EventSyncSucceeded, EventSyncFailed, EventSyncWaiting, EventSyncCanceled, EventSyncDiscarded, EventGuardBlocked}
}

// TimelineEvent is what happened to a resource at a time: the run that is the reference, the definition set it took (0 for none), and a
// short sentence of the template of its kind.
type TimelineEvent struct {
	At            time.Time
	ResourceKind  string
	ResourceID    string
	Kind          string
	Severity      string
	RunID         RunID
	DefinitionSet int64
	Summary       string
}

// TimelineOf is the event of a run of a source.
func TimelineOf(r Run) TimelineEvent {
	e := TimelineEvent{ResourceKind: TimelineKindSource, ResourceID: r.Source, RunID: r.ID, DefinitionSet: r.Definitions.No, At: r.UpdatedAt, Severity: SeverityInfo}
	objects := func(change string) int {
		n := 0
		for _, t := range r.Report.Diff.Tally {
			if t.Kind == ingest.DiffObject && t.Change == change {
				n += t.Rows
			}
		}
		return n
	}
	counts := fmt.Sprintf("%d objects added, %d changed, %d closed", objects(timelineChangeAdded), objects(timelineChangeChanged), objects(timelineChangeRetired))
	switch {
	case r.Stage == string(ingest.RunSucceeded):
		e.Kind, e.At = EventSyncSucceeded, r.EndedAt
		e.Summary = fmt.Sprintf("run %s succeeded: %s", kernel.RunRef(r.ID), counts)
	case r.Stage == string(ingest.RunFailed):
		e.Kind, e.At, e.Severity = EventSyncFailed, r.EndedAt, SeverityError
		e.Summary = fmt.Sprintf("run %s failed (%s)", kernel.RunRef(r.ID), orWord(r.End.Class, "unknown"))
	case r.Stage == string(ingest.RunCanceled) && r.End.Code == string(ingest.CodeGuardStop):
		e.Kind, e.At, e.Severity = EventGuardBlocked, r.EndedAt, SeverityWarning
		e.Summary = fmt.Sprintf("run %s was stopped by the safeguards before its apply", kernel.RunRef(r.ID))
	case r.Stage == string(ingest.RunCanceled):
		e.Kind, e.At = EventSyncCanceled, r.EndedAt
		e.Summary = fmt.Sprintf("run %s was canceled (%s)", kernel.RunRef(r.ID), orWord(r.End.Code, "canceled"))
	case r.Stage == string(ingest.RunDiscarded):
		e.Kind, e.At = EventSyncDiscarded, r.EndedAt
		e.Summary = fmt.Sprintf("run %s was discarded", kernel.RunRef(r.ID))
	case r.Stage == string(ingest.RunAwaitingConfirmation):
		e.Kind, e.Severity = EventSyncWaiting, SeverityWarning
		e.Summary = fmt.Sprintf("run %d waits for a confirm: %s", r.ID, counts)
	default:
		e.Kind, e.At = EventSyncRunning, r.StartedAt
		e.Summary = fmt.Sprintf("run %d is %s", r.ID, r.Stage)
	}
	return e
}

func orWord(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
