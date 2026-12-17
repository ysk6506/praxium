package ingest

import (
	"context"
	"errors"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What a run of a KG waits for in another run of the KG (ADR-0260). The runs of one KG go through one gate, one at a time, the runs of older
// definition sets first (ADR-0156); a run that waits for a person is no part of that line (it reads by the newest definitions when it is confirmed, ADR-0235).

// The reasons a run waits for another run.
const (
	// WaitKGBusy: another run of the KG is at work (computing, applying, writing volatile values or cleaning), and the gate is its.
	WaitKGBusy = "kg_busy"
	// WaitOlderDefinitions: another run of the KG reads by older definitions (or by none) and is not over, and goes first.
	WaitOlderDefinitions = "older_definitions"
)

// RunWait is the run another run waits for, and why.
type RunWait struct {
	Run    int64
	Reason string
}

// RunSet is the definition set a run keeps: its number D-n and its effective hash (ADR-0156). The zero value is no set.
type RunSet struct {
	No   int64
	Hash kernel.Hash
}

// GateError is CodeKGGateTaken with the run the move waits for: it is the same error to every caller that looks at its code, and a caller that
// names the run in its answer reads it with WaitOf.
type GateError struct {
	Wait RunWait
	err  error
}

// NewGateError is the refusal of a move of a run for the run it waits for, with the words of the error.
func NewGateError(wait RunWait, format string, args ...any) *GateError {
	return &GateError{Wait: wait, err: kernel.Errorf(CodeKGGateTaken, format, args...)}
}

func (e *GateError) Error() string { return e.err.Error() }
func (e *GateError) Unwrap() error { return e.err }

// WaitOf is the run an error of the gate says a run waits for, when it says one.
func WaitOf(err error) (RunWait, bool) {
	var g *GateError
	if errors.As(err, &g) {
		return g.Wait, true
	}
	return RunWait{}, false
}

// RunWaiter is the port that says what a run waits for in another run, read from the record at the time of the call: a run that is receiving
// and has its source received, which waits for the gate or for an older run, a run at work whose KG cannot move to its set for a run before it, and a run that waits
// for a person, whose confirm would be refused the same way. kept is the definition set the confirm would give the run (the zero value is the set it keeps now). No run to wait for is false.
type RunWaiter interface {
	RunWaitOf(ctx context.Context, no int64, kept RunSet) (RunWait, bool, error)
}
