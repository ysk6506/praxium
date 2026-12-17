package ingestsvc

import (
	"errors"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What a transport (adapter.http) needs to tell why a call was refused and to name what the service takes, without importing the
// runner's unit (ADR-0135): the codes the service's errors carry, the classes of a failure, the stages of a run, the reasons a start may
// accept and the grammar of the id of a source. They are the runner's own values, not copies of them.

// The codes of the record of runs that a call of the service can end with.
const (
	// CodeRunOpen is a start of a source that has a run that is not over (ExistingRun says which).
	CodeRunOpen = ingest.CodeRunOpen
	// CodeRunStage is a cancel of a run that is over.
	CodeRunStage = ingest.CodeRunStage
	// CodeKGGateTaken is a confirm of a run whose KG has another run at work: the run goes on waiting.
	CodeKGGateTaken = ingest.CodeKGGateTaken
	// CodeRunHeld is a confirm of a run another server has just taken.
	CodeRunHeld = ingest.CodeRunHeld
)

// StageAwaitingConfirmation is the stage of a run that waits for its review.
const StageAwaitingConfirmation = string(ingest.RunAwaitingConfirmation)

// The codes of a run that cannot start for a reason of the assembly of a server (the composition root gives the error).
const (
	// CodeSourceNotOnServer is a source of an adapter a server does not read yet: the file adapter, whose files a server has no input
	// folder for (I-8, D12).
	CodeSourceNotOnServer kernel.Code = "ingest_source_not_on_server"
	// CodeOwnDatabaseUnresolved is a host of the product's own PostgreSQL that cannot be looked up now, so the run cannot be kept away
	// from it and does not start.
	CodeOwnDatabaseUnresolved kernel.Code = "ingest_own_database_unresolved"
)

// CodeSourceDisabled is a start of a source whose definition says "disabled": true. A source is stopped and not deleted (REQ-438); the
// person starts it again by storing the definition without it.
const CodeSourceDisabled kernel.Code = "ingest_source_disabled"

// CodeSourceStreamOnly is a start of a source of the kafka adapter: the server reads it all the time (ADR-0231) and a run reads nothing of it.
const CodeSourceStreamOnly kernel.Code = "ingest_source_stream_only"

// CodeSourceHeld is a start of a source that an operator put on hold, as when a secret it uses may have leaked (REQ-217). The operator lets it go.
const CodeSourceHeld kernel.Code = "ingest_source_held"

// The codes of a start that is refused for the source's sake (REQ-112).
const (
	// CodeBreakerOpen is a start of a source that failed again and again and is left alone until a time (BreakerOpenUntil says).
	CodeBreakerOpen kernel.Code = "ingest_source_breaker_open"
	// CodeOutsideWindow is a start of a source at a time its windows do not allow.
	CodeOutsideWindow kernel.Code = "ingest_source_outside_window"
)

// MaxPage is how many runs a page of a list holds at most, whatever limit is asked.
const MaxPage = ingest.MaxRunListLimit

// EndClass is the class a run that failed ends with.
type EndClass = ingest.EndClass

// The classes a failure of a start says (ClassOf).
const (
	EndConfig    = ingest.EndConfig
	EndTransient = ingest.EndTransient
	EndProduct   = ingest.EndProduct
)

// AcceptCodes are the reasons of the safeguards a start may accept, sorted.
func AcceptCodes() []string { return ingest.GuardCodes() }

// acceptError is a start refused for what it accepts: a reason the safeguards do not give, a word that is not a reason code, or too many.
// It is the invalid_value of checkAccept and tells so, which another invalid_value of a start does not.
type acceptError struct{ err error }

func (e *acceptError) Error() string { return e.err.Error() }
func (e *acceptError) Unwrap() error { return e.err }

// AcceptRefused says whether a start was refused for the safeguards it accepts.
func AcceptRefused(err error) bool {
	var a *acceptError
	return errors.As(err, &a)
}

// StageNames are the stages a run has, the work first and then the ends.
func StageNames() []string {
	stages := ingest.RunStages()
	out := make([]string, 0, len(stages))
	for _, s := range stages {
		out = append(out, string(s))
	}
	return out
}

// StageOver says whether a run in the stage has ended; a word that is no stage has not.
func StageOver(stage string) bool { return ingest.RunStage(stage).Over() }

// ValidID says whether the text follows the grammar of the id of a source (a dataset, a feed).
func ValidID(id string) bool { return ingest.ValidID(id) }

// The ways a run is applied (StartApply).
const (
	ApplyAutomatic         = ingest.ApplyAutomatic
	ApplyAfterConfirmation = ingest.ApplyAfterConfirmation
)

// The reasons a run is applied after confirmation although it was started to be applied at once (Run.ApplyReason).
const (
	ApplyReasonFirstRun = ingest.ApplyReasonFirstRun
	ApplyReasonSchedule = ingest.ApplyReasonSchedule
)
