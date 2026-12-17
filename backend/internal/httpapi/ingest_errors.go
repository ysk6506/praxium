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
		return "conflict.state_not_allowed", gateParams(err, ref)
	case graph.CodeKGNotFound:
		return "not_found.resource", map[string]any{"resource": "kg", "id": ref.kg}
	case kernel.CodeNotFound:
		return "not_found.resource", missing(ref)
	}
	switch ingestsvc.ClassOf(err) {
	case ingestsvc.EndConfig:
		return "conflict.ingest_config_error", configParams(code)
	case ingestsvc.EndTransient:
		return "server.unavailable", nil
	}
	return "server.internal", nil
}

// gateParams are the params of a move of a run that the gate of its KG refused: the reason (kg_busy, or older_definitions when a run of older definitions goes
// first) and, when the refusal names the run it waits for, that run and what to do (ADR-0260). A refusal that names none is kg_busy as it always was.
func gateParams(err error, ref ingestRef) map[string]any {
	params := map[string]any{"resource": "sync-run", "id": ref.run, "reason": "kg_busy"}
	wait, ok := ingestsvc.WaitOf(err)
	if !ok || wait.Run <= 0 {
		return params
	}
	other := kernel.RunRef(wait.Run)
	params["run_id"], params["reason"] = other, wait.Reason
	if wait.Reason == ingestsvc.WaitOlderDefinitions {
		params["message"] = "The run " + other + " of this KG reads by older definitions and is not over: it goes first, and this run is confirmed after it, since it reads by the newest definitions."
		params["fix"] = "Wait until " + other + " ends (GET /v1/sync-runs/" + other + "), or end it yourself: POST /v1/sync-runs/" + other + ":cancel, or :discard when it waits for review. Then confirm again."
		return params
	}
	params["message"] = "The run " + other + " of this KG is at work, and a KG has one run at work at a time."
	params["fix"] = "Wait until " + other + " ends (GET /v1/sync-runs/" + other + "), or cancel it with POST /v1/sync-runs/" + other + ":cancel. Then confirm again."
	return params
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

// entranceProblem is the answer to what is refused for the source, the KG or the entrance: a KG that is not to be written now, a source that is stopped (sourceStops), one
// that takes no push, a dataset it does not have, and a store that cannot mask.
func entranceProblem(err error, ref ingestRef) (string, map[string]any, bool) {
	if problem, params, ok := streamProblem(err); ok {
		return problem, params, true
	}
	if reason, ok := ingestsvc.KGBusyReason(err); ok {
		return "conflict.state_not_allowed", kgBusyParams(ref, reason), true
	}
	code := kernel.CodeOf(err)
	if reason, ok := sourceStops[code]; ok {
		return "conflict.state_not_allowed", sourceStopParams(ref.source, reason), true
	}
	switch code {
	case ingestsvc.CodePushClosed:
		return "conflict.state_not_allowed", sourceStopParams(ref.source, "push_closed"), true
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

// sourceStopWords are the sentence and the fix of a start that is refused for the source's own sake, by the reason: the reason is in the sentence, not only in the params.
var sourceStopWords = map[string][2]string{
	"disabled":       {"The source is disabled in its definition, so it starts no run.", "Store the definition of the source without disabled: true, then start the run again."},
	"breaker_open":   {"The source failed again and again, so its breaker is open and it is left alone for a while (breaker_open_until in the source says until when).", "Find out why its runs fail (GET /v1/sync-runs?filter[source_id][equals]=...), then close the breaker with POST /v1/sources/{source_id}:reset-breaker, or wait until it closes by itself."},
	"outside_window": {"The source may be read only in its windows, and it is not in one now.", "Start it in one of its windows (the windows are in the source), or change them in its definition."},
	"held":           {"The source is on hold: an operator paused it, or a secret it uses may have leaked.", "Resume the source with POST /v1/sources/{source_id}:resume (a hold that a secret put on it is let go with the secret), then start the run again."},
	"stream_only":    {"The source is read by the server all the time and has no run.", "Do not start a run of it; the server reads it by itself."},
	"push_closed":    {"The source takes no push now.", "Open its push in the definition of the source, or send the rows by a run."},
}

// sourceStopParams are the params of a start refused for the source: the resource, the reason, and the sentence and the fix of the reason.
func sourceStopParams(source, reason string) map[string]any {
	params := map[string]any{"resource": "source", "id": source, "reason": reason}
	if words, ok := sourceStopWords[reason]; ok {
		params["message"], params["fix"] = words[0], words[1]
	}
	return params
}

// kgBusyParams are the params of a start refused because the KG is not to be written now.
func kgBusyParams(ref ingestRef, reason string) map[string]any {
	params := map[string]any{"resource": "kg", "id": ref.kg, "reason": reason}
	switch reason {
	case ingestsvc.BusyApplyHalfDone:
		params["message"] = "The KG has an apply that is half done and no run holds it: a move to the hash key of the installation was stopped. No run is written into the KG until the move is finished."
		params["fix"] = "Finish the move: POST /v1/kgs/{kg}/rekeys, follow the job (GET /v1/kgs/{kg}/rekeys/{rekey_id}) until it is succeeded, then start the run again."
	case ingestsvc.BusyRekey:
		params["message"] = "The KG is being moved to the hash key of the installation, so no run is written into it until the move ends."
		params["fix"] = "Follow the job (GET /v1/kgs/{kg}/rekeys), or stop it with POST /v1/kgs/{kg}/rekeys/{rekey_id}:cancel, then start the run again."
	default:
		params["message"] = "The KG is being deleted, so no run is written into it."
		params["fix"] = "Read the request (GET /v1/kg-deletions) and wait until it is deleted; a deletion that failed is taken up with POST /v1/kg-deletions/{deletion_id}:retry."
	}
	return params
}

// configParams are the params of a start that the definitions, the secrets or the key of the source keep from going on: the code and a sentence that says what to mend
// (the words of the error are the server's own and are in its log, under the trace id).
func configParams(code kernel.Code) map[string]any {
	params := map[string]any{"code": string(code)}
	switch code {
	case kernel.CodeConflict:
		params["message"] = "The run cannot start: the KG it names cannot be made or used because it conflicts with a KG that exists."
		params["fix"] = "Name the KG by the id that GET /v1/kgs gives, or make it with POST /v1/kgs, then start the run again."
	case ingestsvc.CodeSecretUnavailable:
		params["message"] = "The run cannot start: a secret the source refers to is not put in, or its version is retired."
		params["fix"] = "Put the secret in: POST /v1/secrets makes it and POST /v1/secrets/{secret_id}/versions gives it a value (or praxium secret put), then start the run again."
	}
	return params
}
