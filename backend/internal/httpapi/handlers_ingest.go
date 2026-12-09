package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// The routes of the sources of the definitions and of the runs that read them (ADR-0135). They are the transport of the service of the
// runs (ADR-0134): they judge the role, read the request, ask the service and say its answer or its refusal in the words of the contract.
// They never reach the definitions, the secrets or the record of runs themselves, and an answer never holds the server that drives a
// run, its lease, a value of a source or how a source is reached.

// IngestService is what the routes need of the service of the runs; *ingestsvc.Service is it.
type IngestService interface {
	Start(ctx context.Context, kg, source string, accept []string) (ingestsvc.RunID, error)
	Get(ctx context.Context, no ingestsvc.RunID) (ingestsvc.Run, error)
	List(ctx context.Context, f ingestsvc.Filter) (ingestsvc.Page, error)
	Cancel(ctx context.Context, no ingestsvc.RunID) error
	Sources(ctx context.Context) ([]ingestsvc.SourceInfo, error)
	Source(ctx context.Context, id string) (ingestsvc.SourceInfo, error)
}

// operators are the roles that may start and cancel a run: the roles of the ability run_sources.
var operators = []string{string(access.RoleOperator)}

func ingestRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/sources", reader, (*call).listSources),
		get("/v1/sources/{source_id}", reader, (*call).getSource),
		get("/v1/sources/{source_id}/datasets/{dataset_id}/suggestions", reader, (*call).suggestMapping),
		get("/v1/sync-runs", reader, (*call).listSyncRuns),
		post("/v1/sync-runs", operators, (*call).startSyncRun),
		get("/v1/sync-runs/{run_id}", reader, (*call).getSyncRun),
		{method: "POST", path: "/v1/sync-runs/{run_id}:cancel", roles: operators, handle: (*call).cancelSyncRun, mux: "/v1/sync-runs/{run_action}"},
		get("/v1/kgs/{kg}/sources/{source_id}/record-problems", reader, (*call).listRecordProblems),
	}
}

// ingestService is the service of the runs, or the answer of a server that has none: it was not started with -source-ingestion, which is
// not a missing route and says so by its own code. It is asked after the role is judged, so that a caller who may not use the routes is
// not told what the server runs.
func (c *call) ingestService() (IngestService, bool) {
	if c.s.ingest == nil {
		c.fail("server.ingest_disabled", nil)
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.ingest, true
}

// accepted answers 202 with the envelope: the call is taken and its work goes on in the background.
func (c *call) accepted(data any, meta map[string]any) {
	meta["trace_id"] = c.trace
	c.writeJSON(http.StatusAccepted, jsonMediaType, envelope{Data: data, Meta: meta})
}

// audit writes the one line of the audit log of a call that changed something: who, what, and the ids it touched, never a value.
func (c *call) audit(event string, attrs ...any) {
	base := []any{"audit", true, "event", event, "actor", c.subject.ID, "actor_kind", string(c.subject.Kind), "trace_id", c.trace}
	c.s.log.Info("audit", append(base, attrs...)...)
	c.record(event, access.OutcomeOK, attrs)
}

// ingestAction is one entry of meta.allowed_actions of an action that needs the ability run_sources: refused with the reason of the role
// table when the caller lacks it, and with conflict.state when the state of the resource does not allow the action.
func (c *call) ingestAction(action, kind, id string, stateAllows bool) allowedAction {
	d := c.s.authz.Decide(c.subject, access.AbilityRunSources, access.Target{Kind: kind, ID: id})
	entry := allowedAction{Action: action, Allowed: d.Allowed && stateAllows}
	switch {
	case !d.Allowed:
		reason := d.ReasonCode
		entry.ReasonCode = &reason
	case !stateAllows:
		reason := access.ReasonConflictState
		entry.ReasonCode = &reason
	}
	return entry
}

// runNumber reads the number of a run from the path. A word that is no number names no run.
func (c *call) runNumber(text string) (ingestsvc.RunID, bool) {
	no, err := strconv.ParseInt(text, 10, 64)
	if err != nil || no < 1 {
		c.notFound("sync-run", text)
		return 0, false
	}
	return no, true
}

// runAnswer is the data and the meta of one run, as the caller may act on it.
func (c *call) runAnswer(run ingestsvc.Run) (map[string]any, map[string]any) {
	id := strconv.FormatInt(run.ID, 10)
	return runView(run), map[string]any{"allowed_actions": []allowedAction{c.ingestAction("cancel", "sync-run", id, !ingestsvc.StageOver(run.Stage))}}
}

type syncRunStartBody struct {
	KG     string   `json:"kg"`
	Source string   `json:"source_id"`
	Accept []string `json:"accept"`
}

// startErrors are the wrong fields of a start. A source id that follows no grammar of ids names no source, and is refused as a format.
func startErrors(b syncRunStartBody) []fieldError {
	var errs []fieldError
	if b.KG == "" {
		errs = append(errs, field("/kg", "invalid_input.field_required", map[string]any{}))
	}
	switch {
	case b.Source == "":
		errs = append(errs, field("/source_id", "invalid_input.field_required", map[string]any{}))
	case !ingestsvc.ValidID(b.Source):
		errs = append(errs, field("/source_id", "invalid_input.field_format", map[string]any{"expected": "an id of a source"}))
	}
	return errs
}

// startSyncRun serves POST /v1/sync-runs: the run is started and its record is the answer, 202 with its address. A start that is taken
// twice with the same Idempotency-Key is the same run (idem.go); one that is not is refused by the service when the source has a run that
// is not over.
func (c *call) startSyncRun() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	var body syncRunStartBody
	if !c.readIdempotent(&body) {
		return
	}
	if errs := startErrors(body); len(errs) > 0 {
		c.fail("invalid_input.field", nil, errs...)
		return
	}
	no, err := svc.Start(c.r.Context(), body.KG, body.Source, body.Accept)
	if err != nil {
		c.ingestError(err, ingestRef{kg: body.KG, source: body.Source})
		return
	}
	c.audit("sync_run_started", "run_id", no, "kg", body.KG, "source_id", body.Source, "accept", body.Accept)
	run, err := svc.Get(c.r.Context(), no)
	if err != nil {
		c.ingestError(err, ingestRef{run: strconv.FormatInt(no, 10)})
		return
	}
	c.w.Header().Set("Location", "/v1/sync-runs/"+strconv.FormatInt(no, 10))
	data, meta := c.runAnswer(run)
	c.accepted(data, meta)
}

// getSyncRun serves GET /v1/sync-runs/{run_id}.
func (c *call) getSyncRun() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	no, ok := c.runNumber(c.r.PathValue("run_id"))
	if !ok {
		return
	}
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	run, err := svc.Get(c.r.Context(), no)
	if err != nil {
		c.ingestError(err, ingestRef{run: c.r.PathValue("run_id")})
		return
	}
	data, meta := c.runAnswer(run)
	c.ok(data, meta)
}

// cancelSyncRun serves POST /v1/sync-runs/{run_id}:cancel. The ask is kept in the record of runs and the run is told at once when this
// server drives it; the answer is the run, which may still be going.
func (c *call) cancelSyncRun() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	text, ok := c.actionID("run_action", "cancel")
	if !ok {
		return
	}
	no, ok := c.runNumber(text)
	if !ok {
		return
	}
	ref := ingestRef{run: text}
	run, err := svc.Get(c.r.Context(), no)
	if err != nil {
		c.ingestError(err, ref)
		return
	}
	if !c.readIdempotent(&struct{}{}) {
		return
	}
	if ingestsvc.StageOver(run.Stage) {
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "sync-run", "id": text, "stage": run.Stage})
		return
	}
	if err := svc.Cancel(c.r.Context(), no); err != nil {
		c.ingestError(err, ref)
		return
	}
	c.audit("sync_run_cancel_asked", "run_id", no, "kg", run.KG, "source_id", run.Source)
	if run, err = svc.Get(c.r.Context(), no); err != nil {
		c.ingestError(err, ref)
		return
	}
	data, meta := c.runAnswer(run)
	c.accepted(data, meta)
}
