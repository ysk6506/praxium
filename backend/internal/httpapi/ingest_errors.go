package httpapi

import (
	"errors"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What a refusal of the service becomes in the answers of the routes of the runs (ADR-0135). The words of an error are the service's and
// may hold a path or a name of the server's own, so they are never in an answer: the answer has the code of the contract and the ids the
// request named, and the server log has the words under the trace id.

// ingestRef is what a request named, for the answer that a thing it named is not there.
type ingestRef struct{ kg, source, run, dataset string }

// sourceStops are the reasons a start of a source is refused for the source's own sake: its definition says disabled, it failed again and
// again (REQ-112), or it is not a time its windows allow (REQ-112).
var sourceStops = map[kernel.Code]string{
	ingestsvc.CodeSourceDisabled: "disabled",
	ingestsvc.CodeBreakerOpen:    "breaker_open",
	ingestsvc.CodeOutsideWindow:  "outside_window",
	ingestsvc.CodeSourceHeld:     "held",
	// a source of the kafka adapter is read by the server all the time and has no run (ADR-0231)
	ingestsvc.CodeSourceStreamOnly: "stream_only",
}

// ingestProblem is the code and the params an error of the service is answered with.
func ingestProblem(err error, ref ingestRef) (string, map[string]any) {
	if no, ok := ingestsvc.ExistingRun(err); ok {
		return "conflict.ingest_run_open", openRunParams(no, err)
	}
	if ingestsvc.AcceptRefused(err) {
		return "invalid_input.accept_invalid", map[string]any{"allowed": ingestsvc.AcceptCodes()}
	}
	code := kernel.CodeOf(err)
	if problem, params, ok := entranceProblem(err, ref); ok {
		return problem, params
	}
	switch code {
	case ingestsvc.CodeRunOpen:
		return "conflict.ingest_run_open", nil
	case ingestsvc.CodeServiceClosed:
		return "server.ingest_service_closed", nil
	case ingestsvc.CodeRunStage:
		return "conflict.state_not_allowed", map[string]any{"resource": "sync-run", "id": ref.run}
	case ingestsvc.CodeKGGateTaken, ingestsvc.CodeRunHeld:
		return "conflict.state_not_allowed", map[string]any{"resource": "sync-run", "id": ref.run, "reason": "kg_busy"}
	case graph.CodeKGNotFound:
		return "not_found.resource", map[string]any{"resource": "kg", "id": ref.kg}
	case kernel.CodeNotFound:
		return "not_found.resource", missing(ref)
	}
	switch ingestsvc.ClassOf(err) {
	case ingestsvc.EndConfig:
		return "conflict.ingest_config_error", map[string]any{"code": string(code)}
	case ingestsvc.EndTransient:
		return "server.unavailable", nil
	}
	return "server.internal", nil
}

// streamProblem is the answer to a push of the changes of a stream that the buffer did not take: how it is full and when to send again (ADR-0227).
func streamProblem(err error) (string, map[string]any, bool) {
	var full *ingestsvc.StreamFullError
	if !errors.As(err, &full) {
		return "", nil, false
	}
	return "rate_limited.ingest_stream_full", map[string]any{"limit_kind": full.Which, "retry_after_seconds": int(full.RetryAfter.Round(time.Second).Seconds())}, true
}

// openRunParams are the params of the answer to a start that met a run that is not over: the run, and, when the run waits for a person (ADR-0218), why and
// when to send again, so that a sender that was refused knows to keep what it sent.
func openRunParams(no ingestsvc.RunID, err error) map[string]any {
	params := map[string]any{"run_id": kernel.RunRef(no)}
	var open *ingestsvc.OpenRunError
	if !errors.As(err, &open) || open.Reason == "" {
		return params
	}
	params["reason"] = open.Reason
	if open.RetryAfter > 0 {
		params["retry_after_seconds"] = int(open.RetryAfter.Round(time.Second).Seconds())
	}
	return params
}

// entranceProblem is the answer to what is refused for the source or the entrance: a source that is stopped (sourceStops), one that takes no push, a dataset it does not
// have, and a store that cannot mask.
func entranceProblem(err error, ref ingestRef) (string, map[string]any, bool) {
	if problem, params, ok := streamProblem(err); ok {
		return problem, params, true
	}
	code := kernel.CodeOf(err)
	if reason, ok := sourceStops[code]; ok {
		return "conflict.state_not_allowed", map[string]any{"resource": "source", "id": ref.source, "reason": reason}, true
	}
	switch code {
	case ingestsvc.CodePushClosed:
		return "conflict.state_not_allowed", map[string]any{"resource": "source", "id": ref.source, "reason": "push_closed"}, true
	case ingestsvc.CodePushDataset:
		return "not_found.resource", map[string]any{"resource": "dataset", "id": ref.dataset}, true
	case ingestsvc.CodeStreamUnsupported:
		return "server.feature_disabled", map[string]any{"feature": "source_stream", "store": "postgres"}, true
	case ingestsvc.CodeMaskUnsupported:
		return "server.feature_disabled", map[string]any{"feature": "source_masking", "store": "postgres"}, true
	}
	return "", nil, false
}

// missing is the params of a not_found.resource for a run or a source the request named.
func missing(ref ingestRef) map[string]any {
	if ref.run != "" {
		return map[string]any{"resource": "sync-run", "id": ref.run}
	}
	params := map[string]any{"resource": "source"}
	if ref.source != "" {
		params["id"] = ref.source
	}
	return params
}

// ingestError answers an error of the service of the runs. What the person cannot mend by asking again (a definition, a secret, the
// record of runs, a bug) is logged with its words and the trace id of the answer.
func (c *call) ingestError(err error, ref ingestRef) {
	code, params := ingestProblem(err, ref)
	if after, ok := params["retry_after_seconds"].(int); ok && after > 0 {
		c.w.Header().Set("Retry-After", strconv.Itoa(after))
	}
	switch code {
	case "conflict.ingest_config_error", "server.unavailable", "server.internal":
		c.s.log.Warn("a request about the runs of the sources was refused", "code", code, "error", err.Error(), "trace_id", c.trace)
	}
	c.fail(code, params)
}

// kindInvalid says whether an error is the service refusing what a request named (its form is wrong), which is the request's fault.
func kindInvalid(err error) bool { return kernel.CodeOf(err) == kernel.CodeInvalidValue }
