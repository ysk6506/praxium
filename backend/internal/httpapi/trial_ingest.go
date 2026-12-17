package httpapi

import (
	"context"
	"encoding/json"
	"time"
)

// What the routes of the trial ingests need of the service that runs them (ADR-0245, ADR-0241 decision 3). A trial reads a source with a definition
// that is not stored, in a schema of its own, and shows what a run would make of what it read. It writes nothing to a KG and nothing to the state of a
// source. The service is the server's: it holds the limits, the reading, the schema and the record of trials.

// TrialIngests is the service of the trial ingests, or nil on a server that was not started with -source-ingestion.
type TrialIngests interface {
	// Limits are the limits the server holds: the defaults a trial gets and the caps no request may pass.
	Limits() TrialLimits
	// Start reads the candidate against the head of the definitions, refuses what who may not do, and starts the trial in the background.
	Start(ctx context.Context, in TrialStartInput, who ItemsWho) (TrialIngest, error)
	Get(ctx context.Context, id int64) (TrialIngest, error)
	// List gives the trials newest first; an empty CreatedBy is every person's.
	List(ctx context.Context, f TrialListFilter) ([]TrialIngest, error)
	// Cancel asks a trial to stop and gives it as it is then; a trial that is over is given as it is.
	Cancel(ctx context.Context, id int64) (TrialIngest, error)
}

// TrialLimits are the settings of the trials of the server (capabilities.features): what a trial gets when the request names none, and the most it may
// ask for.
type TrialLimits struct {
	MaxRequests, MaxRequestsCap int
	// MaxRecords is for each dataset and MaxRecordsCap for the whole trial.
	MaxRecords, MaxRecordsCap int
	MaxSeconds, MaxSecondsCap int
	MaxConcurrent             int
}

// TrialAsk are the limits a request names; zero is none named.
type TrialAsk struct{ MaxRequests, MaxRecords, MaxSeconds int }

// TrialStartInput is what a trial is started with: the KG and the source, the candidate (items to lay over the head of the definitions, which a branch is
// read as), how much to read and what the caller may do.
type TrialStartInput struct {
	Actor, KG, SourceID string
	Items               []ItemInput
	BranchID            string
	Read                string
	Ask                 TrialAsk
	// CanInspect says the caller holds inspect_sources; a caller that holds run_sources too (AllowConnection of who) may change the connection.
	CanInspect bool
}

// TrialListFilter picks the trials of a list.
type TrialListFilter struct {
	CreatedBy, Source, Stage string
	Before                   int64
	Limit                    int
}

// TrialIngest is one trial. The documents are the ones the contract names (candidate, limits, used, report, guard, reads, end, times, samples); each is JSON, null
// when the trial has none yet.
type TrialIngest struct {
	ID                int64
	KG, SourceID      string
	Stage, Read       string
	CreatedBy         string
	Candidate, Limits json.RawMessage
	Used, Report      json.RawMessage
	Guard             json.RawMessage
	Reads, End, Times json.RawMessage
	Samples           json.RawMessage
	// Overlaps is what the trial found of objects it would make that the KG may have already (the items, how many it found, and whether it listed fewer than that).
	Overlaps           json.RawMessage
	CancelAsked        bool
	StartedAt, EndedAt time.Time
	ExpiresAt          time.Time
}

// TrialBusy is a trial that would pass how many may run at once: What is "server" or "source", Limit what it is held to.
type TrialBusy struct {
	What  string
	Limit int
}

func (e *TrialBusy) Error() string { return "too many trials are open (" + e.What + ")" }

// TrialRunOpen is a trial refused because the source has a run that is not over (RunNo).
type TrialRunOpen struct{ RunNo int64 }

func (e *TrialRunOpen) Error() string { return "the source has a run that is not over" }

// TrialWorkspaceOff is a trial that could not get the schema it works in.
type TrialWorkspaceOff struct{}

func (e *TrialWorkspaceOff) Error() string { return "the schema of the trial could not be made" }
