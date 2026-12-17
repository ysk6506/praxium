package cli

import (
	"errors"
	"fmt"
	"strings"
)

// Exit codes of the client. A problem's group decides the code, so a script
// can tell "log in again" from "not allowed" from "not there" without reading text.
const (
	ExitOK         = 0
	ExitGeneral    = 1
	ExitUsage      = 2
	ExitTransport  = 3
	ExitAuth       = 4
	ExitPermission = 5
	ExitNotFound   = 6
	ExitInvalid    = 7
	ExitConflict   = 8
	ExitRate       = 9
	ExitBlocked    = 10
	ExitStale      = 11
	ExitServer     = 12
)

var groupExit = map[string]int{
	"auth": ExitAuth, "permission": ExitPermission, "not_found": ExitNotFound,
	"invalid_input": ExitInvalid, "conflict": ExitConflict, "rate_limited": ExitRate,
	"blocked": ExitBlocked, "stale": ExitStale, "server": ExitServer,
}

// ProblemError is the problem document of an answer of the server (RFC 9457 with its extension members, ADR-0253).
type ProblemError struct {
	Status      int            `json:"status"`
	Code        string         `json:"code"`
	Detail      string         `json:"detail"`
	Fix         string         `json:"fix"`
	TraceID     string         `json:"trace_id"`
	Params      map[string]any `json:"params"`
	Errors      []FieldProblem `json:"errors"`
	CurrentETag string         `json:"current_etag"`
	// ChangedFields is nil when the server did not say what changed (a 412 that cannot tell).
	ChangedFields []string `json:"changed_fields"`
}

// FieldProblem is one wrong field of a request, as the server names it.
type FieldProblem struct {
	Pointer string         `json:"pointer"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Params  map[string]any `json:"params"`
}

// Error is the one line a person reads: the code, what the server said was wrong, the status and the trace.
func (p *ProblemError) Error() string {
	head := p.Code
	if why := p.Cause(); why != "" {
		head += ": " + why
	}
	line := fmt.Sprintf("%s (HTTP %d, trace %s)", head, p.Status, p.TraceID)
	if p.TraceID == "" {
		line = fmt.Sprintf("%s (HTTP %d)", head, p.Status)
	}
	if p.Fix != "" {
		line += "\nfix: " + p.Fix
	}
	return line + p.changedLine()
}

// changedLine says what changed since the caller read the item, only when the server said (ADR-0253 decision 2). A list that is not there is "the server does
// not know" and says nothing; an empty list is "no value differs".
func (p *ProblemError) changedLine() string {
	switch {
	case p.ChangedFields == nil:
		return ""
	case len(p.ChangedFields) == 0:
		return "\nchanged since you read it: no value differs"
	}
	return "\nchanged since you read it: " + strings.Join(p.ChangedFields, ", ")
}

// Group is the part of the code before the dot.
func (p *ProblemError) Group() string {
	for i := 0; i < len(p.Code); i++ {
		if p.Code[i] == '.' {
			return p.Code[:i]
		}
	}
	return p.Code
}

// usageError is a command line the client cannot read.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

// transportError is a request that got no answer.
type transportError struct{ err error }

func (e transportError) Error() string { return "cannot reach the server: " + e.err.Error() }
func (e transportError) Unwrap() error { return e.err }

// ExitCode maps an error to the exit code of the command.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var problem *ProblemError
	var usage usageError
	var transport transportError
	switch {
	case errors.As(err, &problem):
		if code, ok := groupExit[problem.Group()]; ok {
			return code
		}
		return ExitGeneral
	case errors.As(err, &usage):
		return ExitUsage
	case errors.As(err, &transport):
		return ExitTransport
	}
	return ExitGeneral
}
