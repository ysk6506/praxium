package kgread

import (
	"errors"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What a query that a person wrote and the executor ran can refuse, and the code of the catalogue each refusal becomes. The REST routes
// of the saved queries and the MCP tools of them say the same refusal in the same code (REQ-149, REQ-512): the translation is here and
// each adapter only shows the Problem.

// QueryProblem is one thing wrong in a definition: where it is, the stable code and the sentence.
type QueryProblem struct {
	Pointer, Code, Message, Severity, SQLState string
	Line, Column                               int
}

// The refusals of the service of the queries.
type (
	// QueryInvalid is a definition or a call that is wrong: every problem of it.
	QueryInvalid struct{ Problems []QueryProblem }
	// QueryBroken is a call of a saved query that does not work with the model now.
	QueryBroken struct {
		ID       string
		Problems []QueryProblem
	}
	// QueryStale is a change of a query that another change came before.
	QueryStale struct{ ID string }
	// QueryVersionMissing is a call pinned to a sealed version the KG does not have.
	QueryVersionMissing struct{ ID string }
	// QueryRefused is a query the executor did not answer: Reason is its stable reason, Message its fixed sentence, Value what the database said.
	QueryRefused struct {
		Reason, Message, SQLState, Value string
		RetryAfter                       time.Duration
		// Floor and FloorAt are, for history_gone, the oldest change number that can be read and when it was applied.
		Floor   int64
		FloorAt time.Time
	}
)

func (e *QueryInvalid) Error() string {
	lines := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		lines[i] = p.Pointer + ": " + p.Message
	}
	return strings.Join(lines, "; ")
}
func (e *QueryBroken) Error() string { return "the saved query " + e.ID + " does not work now" }
func (e *QueryStale) Error() string {
	return "the saved query " + e.ID + " was changed after it was read"
}
func (e *QueryVersionMissing) Error() string { return "no version " + e.ID + " in the KG" }
func (e *QueryRefused) Error() string        { return e.Reason + ": " + e.Message }

// QueryProblemViews are the problems of a definition as an answer shows them.
func QueryProblemViews(ps []QueryProblem) []map[string]any {
	out := make([]map[string]any, 0, len(ps))
	for _, p := range ps {
		v := map[string]any{"pointer": p.Pointer, "code": p.Code, "message": p.Message, "severity": p.Severity}
		if p.Line > 0 {
			v["line"], v["column"] = p.Line, p.Column
		}
		if p.SQLState != "" {
			v["sqlstate"] = p.SQLState
		}
		out = append(out, v)
	}
	return out
}

func queryProblemParams(p QueryProblem) map[string]any {
	m := map[string]any{"message": p.Message}
	if p.Line > 0 {
		m["line"], m["column"] = p.Line, p.Column
	}
	if p.SQLState != "" {
		m["sqlstate"] = p.SQLState
	}
	return m
}

// QueryProblemOf turns an error of the service of the queries into the problem of the catalogue. resource and id say what was asked for (a
// saved query) and kg the KG the call named; known is false for an error that no code names, which the adapter logs: the problem is then server.unavailable.
func QueryProblemOf(err error, resource, id, kg string) (p *Problem, known bool) {
	var (
		invalid *QueryInvalid
		broken  *QueryBroken
		stale   *QueryStale
		refused *QueryRefused
		version *QueryVersionMissing
	)
	switch {
	case errors.As(err, &invalid):
		fields := make([]FieldError, len(invalid.Problems))
		for i, q := range invalid.Problems {
			fields[i] = field(q.Pointer, q.Code, queryProblemParams(q))
		}
		return &Problem{Code: "invalid_input.field", Fields: fields}, true
	case errors.As(err, &broken):
		return &Problem{Code: "conflict.state_not_allowed", Params: map[string]any{"resource": resource, "id": id, "reason": "saved_query_broken",
			"problems": QueryProblemViews(broken.Problems)}}, true
	case errors.As(err, &stale):
		return &Problem{Code: "conflict.version_mismatch", Params: map[string]any{"id": stale.ID}}, true
	case errors.As(err, &version):
		return NotFound("graph_version", version.ID), true
	case errors.As(err, &refused):
		if refused.Reason == "history_gone" && refused.Floor > 0 {
			return HistoryExpired("", refused.Floor, refused.FloorAt, false), true
		}
		return refusedQuery(refused, kg), true
	}
	if gone, ok := graph.HistoryGoneOf(err); ok {
		return HistoryExpired(gone.Requested, gone.Floor, gone.FloorAt, false), true
	}
	switch kernel.CodeOf(err) {
	case kernel.CodeNotFound:
		return NotFound(resource, id), true
	case kernel.CodeConflict:
		return &Problem{Code: "conflict.state_not_allowed", Params: map[string]any{"resource": resource, "id": id, "message": PlainMessage(err)}}, true
	}
	return &Problem{Code: "server.unavailable"}, false
}

// refusedQuery says what the executor refused in the code of the catalogue: who may not, the busy pool, a query that is off, a server that
// cannot answer now, and for the rest (the text, the database, a limit) the one code of a query that failed, with the stable reason in params.
func refusedQuery(r *QueryRefused, kg string) *Problem {
	why := map[string]any{"reason": r.Reason, "message": r.Message}
	switch r.Reason {
	case "forbidden":
		return &Problem{Code: "permission.role_missing", Params: why}
	case "busy":
		p := &Problem{Code: "rate_limited.concurrency", Params: why}
		if r.RetryAfter > 0 {
			p.RetryAfter = int((r.RetryAfter + time.Second - 1) / time.Second)
		}
		return p
	case "killed":
		return &Problem{Code: "conflict.state_not_allowed", Params: why}
	case "not_found":
		return NotFound("kg", kg)
	case "generation_changed":
		return &Problem{Code: "conflict.generation_changed"}
	case "not_ready":
		return &Problem{Code: "stale.min_seq_not_reached", Params: why}
	case "history_gone": // a refusal that does not say where the history starts (the retention of ADR-0240 always does)
		return &Problem{Code: "stale.since_too_old", Params: why}
	case "unhardened", "internal", "cancelled":
		return &Problem{Code: "server.unavailable", Params: why}
	}
	if r.SQLState != "" {
		why["sqlstate"] = r.SQLState
	}
	if r.Value != "" {
		why["value"] = r.Value
	}
	return &Problem{Code: "invalid_input.query_failed", Params: why}
}
