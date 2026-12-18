package httpapi

import (
	"context"
	"net/http"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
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

// RunReviewService is what the routes of the review of a run need besides IngestService (ADR-0183): a start that says how the run is applied,
// and the confirm and the discard of a run that waits for its review. *ingestsvc.Service is it; a service that is not leaves the routes
// answering that the server takes no part in the runs of sources, and a start that says nothing of how it is applied goes on as before.
type RunReviewService interface {
	StartApply(ctx context.Context, kg, source string, accept []string, mode string) (ingestsvc.RunID, error)
	Confirm(ctx context.Context, no ingestsvc.RunID) error
	Discard(ctx context.Context, no ingestsvc.RunID) error
}

// operators are the roles that may start and cancel a run: the roles of the ability run_sources.
var operators = []string{string(access.RoleOperator)}

func ingestRoutes() []routeSpec {
	specs := []routeSpec{
		get("/v1/sources", reader, (*call).listSources),
		get("/v1/sources/{source_id}", reader, (*call).getSource),
		get("/v1/sources/{source_id}/datasets/{dataset_id}/suggestions", reader, (*call).suggestMapping),
		get("/v1/sources/{source_id}/dataset-candidates", reader, (*call).datasetCandidates),
		get("/v1/sync-runs", reader, (*call).listSyncRuns),
		post("/v1/sync-runs", operators, (*call).startSyncRun),
		get("/v1/sync-runs/{run_id}", reader, (*call).getSyncRun),
		{method: "POST", path: "/v1/sync-runs/{run_id}:cancel", roles: operators, handle: (*call).cancelSyncRun, mux: "/v1/sync-runs/{run_action}"},
		{method: "POST", path: "/v1/sync-runs/{run_id}:confirm", roles: operators, handle: (*call).confirmSyncRun, mux: "/v1/sync-runs/{run_action}"},
		{method: "POST", path: "/v1/sync-runs/{run_id}:discard", roles: operators, handle: (*call).discardSyncRun, mux: "/v1/sync-runs/{run_action}"},
		{method: "POST", path: "/v1/sync-runs/{run_id}:rerun", roles: operators, handle: (*call).rerunSyncRun, mux: "/v1/sync-runs/{run_action}"},
		{method: "POST", path: "/v1/sources/{source_id}:pause", roles: operators, handle: (*call).pauseSource, mux: "/v1/sources/{source_action}"},
		{method: "POST", path: "/v1/sources/{source_id}:resume", roles: operators, handle: (*call).resumeSource, mux: "/v1/sources/{source_action}"},
		{method: "POST", path: "/v1/sources/{source_id}:reset-breaker", roles: operators, handle: (*call).resetSourceBreaker, mux: "/v1/sources/{source_action}"},
		get("/v1/kgs/{kg}/sources/{source_id}/record-problems", reader, (*call).listRecordProblems),
		get("/v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/raw-records", reader, (*call).listRawRecords),
		get("/v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/field-masks", reader, (*call).listFieldMasks),
	}
	return append(specs, pushRoutes()...)
}

// ingestService is the service of the runs, or the answer of a server that has none: it was not started with -source-ingestion, which is
// not a missing route and says so by its own code. It is asked after the role is judged, so that a caller who may not use the routes is
// not told what the server runs.
func (c *call) ingestService() (IngestService, bool) {
	if c.s.ingest == nil {
		c.featureOff(featureIngest)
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
	return c.abilityHint(action, access.AbilityRunSources, kind, id, stateAllows)
}

// runNumber reads the number of a run from its id in the path (R-000007, ADR-0253). A word that is no id of a run names no run, a bare number among them.
func (c *call) runNumber(text string) (ingestsvc.RunID, bool) {
	no, ok := kernel.ParseRunRef(text)
	if !ok {
		c.fail("not_found.resource", map[string]any{"resource": "sync-run", "id": text,
			"fix": "A run is named by its id, R- and six digits (for example R-000007), as GET /v1/sync-runs gives it; a bare number or any other form names no run."})
		return 0, false
	}
	return no, true
}

// runAnswer is the data and the meta of one run, as the caller may act on it.
func (c *call) runAnswer(run ingestsvc.Run) (map[string]any, map[string]any) {
	id := kernel.RunRef(run.ID)
	over := ingestsvc.StageOver(run.Stage)
	actions := []allowedAction{c.ingestAction("cancel", "sync-run", id, !over), c.ingestAction("rerun", "sync-run", id, over && c.rerunnable(run.Source, run.KG))}
	if run.ApplyMode == ingestsvc.ApplyAfterConfirmation {
		// only a run that is applied after its review has a confirm and a discard to offer
		waiting := run.Stage == ingestsvc.StageAwaitingConfirmation
		// a confirm that another run of the KG keeps from going on is refused now, which the entry says (run.Waiting is the run, and the run reads it); the discard is not
		actions = append(actions, c.reviewAction("confirm", id, waiting && run.Waiting == nil), c.reviewAction("discard", id, waiting))
	}
	return c.runOut(c.newSight().shown(run)), map[string]any{"allowed_actions": actions}
}

// reviewAction is an entry of meta.allowed_actions of the confirm or the discard of a run: they need the ability confirm_guards.
func (c *call) reviewAction(action, id string, waiting bool) allowedAction {
	return c.abilityHint(action, access.AbilityConfirmGuards, "sync-run", id, waiting)
}

// reviewService is the service of the review of runs, or the answer that the server has none.
func (c *call) reviewService(svc IngestService) (RunReviewService, bool) {
	r, ok := svc.(RunReviewService)
	if !ok {
		c.featureOff(featureIngest)
	}
	return r, ok
}

// RunReadService is what a start needs that says how much is read (REQ-124): StartRead with whole true reads the incremental datasets of the
// source whole, for the comparison that finds what is gone. *ingestsvc.Service is it.
type RunReadService interface {
	StartRead(ctx context.Context, kg, source string, accept []string, mode string, whole bool) (ingestsvc.RunID, error)
}

type syncRunStartBody struct {
	KG     string   `json:"kg"`
	Source string   `json:"source_id"`
	Accept []string `json:"accept"`
	Apply  string   `json:"apply"`
	// Read is "" or "incremental" (the incremental datasets are read after their cursors) or "full" (every dataset is read whole).
	Read string `json:"read"`
}

// applyModes are the ways a start says a run is applied, and the mode of the record of runs each is.
var applyModes = map[string]string{"": ingestsvc.ApplyAutomatic, "auto": ingestsvc.ApplyAutomatic, "after_review": ingestsvc.ApplyAfterConfirmation}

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
	if _, ok := applyModes[b.Apply]; !ok {
		errs = append(errs, field("/apply", "invalid_input.field_format", map[string]any{"expected": "auto or after_review"}))
	}
	if b.Read != "" && b.Read != "incremental" && b.Read != "full" {
		errs = append(errs, field("/read", "invalid_input.field_format", map[string]any{"expected": "incremental or full"}))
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
	no, ok := c.beginRun(svc, body)
	if !ok {
		return
	}
	c.audit("sync_run_started", "run_id", kernel.RunRef(no), "kg", body.KG, "source_id", body.Source, "accept", body.Accept, "apply", applyModes[body.Apply], "read", body.Read)
	c.answerStarted(svc, no, nil)
}

// answerStarted says a run that was started: 202 with the run and its Location. meta is added to the meta of the answer.
func (c *call) answerStarted(svc IngestService, no ingestsvc.RunID, meta map[string]any) {
	run, err := svc.Get(c.r.Context(), no)
	if err != nil {
		c.ingestError(err, ingestRef{run: kernel.RunRef(no)})
		return
	}
	c.w.Header().Set("Location", "/v1/sync-runs/"+kernel.RunRef(no))
	data, m := c.runAnswer(run)
	for k, v := range meta {
		m[k] = v
	}
	c.accepted(data, m)
}

// beginRun starts the run a start body asks for. It answers the problem itself and says false when the run is not started.
func (c *call) beginRun(svc IngestService, body syncRunStartBody) (ingestsvc.RunID, bool) {
	var no ingestsvc.RunID
	var err error
	if body.Read == "full" {
		rs, ok := svc.(RunReadService)
		if !ok {
			c.featureOff(featureIngest)
			return 0, false
		}
		no, err = rs.StartRead(c.r.Context(), body.KG, body.Source, body.Accept, applyModes[body.Apply], true)
	} else if mode := applyModes[body.Apply]; mode == ingestsvc.ApplyAutomatic {
		no, err = svc.Start(c.r.Context(), body.KG, body.Source, body.Accept)
	} else if rs, ok := c.reviewService(svc); ok {
		no, err = rs.StartApply(c.r.Context(), body.KG, body.Source, body.Accept, mode)
	} else {
		return 0, false
	}
	if err != nil {
		c.ingestError(err, ingestRef{kg: body.KG, source: body.Source})
		return 0, false
	}
	return no, true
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
	// a run of a source or a KG the caller reads nothing of is not found, as a run that is not there (REQ-1232)
	if !c.newSight().run(run) {
		c.notFound("sync-run", c.r.PathValue("run_id"))
		return
	}
	data, meta := c.runAnswer(run)
	if c.notModified(tagOf(data)) {
		return
	}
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
	c.audit("sync_run_cancel_asked", "run_id", kernel.RunRef(no), "kg", run.KG, "source_id", run.Source)
	if run, err = svc.Get(c.r.Context(), no); err != nil {
		c.ingestError(err, ref)
		return
	}
	data, meta := c.runAnswer(run)
	c.w.Header().Set("Location", "/v1/sync-runs/"+text)
	c.accepted(data, meta)
}

// confirmSyncRun serves POST /v1/sync-runs/{run_id}:confirm: a run that waits for its review is computed again and applied if its
// difference is the one that was shown (ADR-0183). The answer is the run, computing again; the caller reads it until it is over or waits
// again with a difference that changed. The KG whose gate another run holds is conflict.state_not_allowed with the reason kg_busy.
func (c *call) confirmSyncRun() {
	c.reviewVerb("confirm", "sync_run_confirmed", func(rs RunReviewService, no ingestsvc.RunID) error { return rs.Confirm(c.r.Context(), no) })
}

// discardSyncRun serves POST /v1/sync-runs/{run_id}:discard: a run that waits for its review ends with nothing changed.
func (c *call) discardSyncRun() {
	c.reviewVerb("discard", "sync_run_discarded", func(rs RunReviewService, no ingestsvc.RunID) error { return rs.Discard(c.r.Context(), no) })
}

// reviewVerb is what the confirm and the discard share: the run is read, the idempotent body is read, the state is judged, the service
// is asked and the run is answered with 202 and audited.
func (c *call) reviewVerb(verb, event string, do func(RunReviewService, ingestsvc.RunID) error) {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	rs, ok := c.reviewService(svc)
	if !ok {
		return
	}
	text, ok := c.actionID("run_action", verb)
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
	if run.Stage != ingestsvc.StageAwaitingConfirmation {
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "sync-run", "id": text, "stage": run.Stage})
		return
	}
	if err := do(rs, no); err != nil {
		c.ingestError(err, ref)
		return
	}
	c.audit(event, "run_id", kernel.RunRef(no), "kg", run.KG, "source_id", run.Source)
	if run, err = svc.Get(c.r.Context(), no); err != nil {
		c.ingestError(err, ref)
		return
	}
	data, meta := c.runAnswer(run)
	c.w.Header().Set("Location", "/v1/sync-runs/"+text)
	c.accepted(data, meta)
}
