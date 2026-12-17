package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The routes of the trial ingests (ADR-0245): a source is read with a definition that is not stored, in a schema of its own, and what a run would make of it
// is shown. The one who starts a trial sees it, and so does an admin; a trial of someone else is not found. Starting one reaches the source, so it needs
// edit_definitions and, for a candidate that keeps the connection of the source, inspect_sources, or run_sources for one that changes it (the same two the
// check of a definition that is not stored takes).

// trialRoles are the roles of the routes: the editors, who write definitions, and the admins, who read every trial.
var trialRoles = []string{string(access.RoleEditor), string(access.RoleAdmin)}

func trialRoutes() []routeSpec {
	return []routeSpec{
		post("/v1/trial-ingests", trialRoles, (*call).startTrialIngest),
		get("/v1/trial-ingests", trialRoles, (*call).listTrialIngests),
		get("/v1/trial-ingests/{trial_id}", trialRoles, (*call).getTrialIngest),
		{method: "POST", path: "/v1/trial-ingests/{trial_id}:cancel", roles: trialRoles, handle: (*call).cancelTrialIngest, mux: "/v1/trial-ingests/{trial_action}"},
	}
}

// trialService is the service of the trials, or the answer of a server that has none.
func (c *call) trialService() (TrialIngests, bool) {
	if c.s.trials == nil {
		c.featureOff(featureIngest)
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.trials, true
}

// trialStartBody is the body of the start. The candidate is one of two: the items to lay over the head, or a branch.
type trialStartBody struct {
	KG        string         `json:"kg"`
	SourceID  string         `json:"source_id"`
	Candidate trialCandidate `json:"candidate"`
	Read      string         `json:"read"`
	Limits    struct {
		MaxRequests int `json:"max_requests"`
		MaxRecords  int `json:"max_records"`
		MaxSeconds  int `json:"max_seconds"`
	} `json:"limits"`
}

type trialCandidate struct {
	Items    []itemBody `json:"items"`
	BranchID string     `json:"branch_id"`
}

func (c *call) trialStartErrors(b trialStartBody, lim TrialLimits) []fieldError {
	var errs []fieldError
	if b.KG == "" {
		errs = append(errs, field("/kg", "invalid_input.field_required", map[string]any{"message": "name the KG the trial reads into: its id or alias (GET /v1/kgs lists them)"}))
	}
	switch {
	case b.SourceID == "":
		errs = append(errs, field("/source_id", "invalid_input.field_required", map[string]any{"message": "a trial is of one source: name it by its id (GET /v1/sources lists them), and the candidate is the items or the branch_id to lay over the head, or none to try the definitions the server holds"}))
	case !ingestsvc.ValidID(b.SourceID):
		errs = append(errs, field("/source_id", "invalid_input.field_format", map[string]any{"expected": "an id of a source"}))
	}
	// a trial with no candidate tries the definitions the server holds (ADR-0254 decision 5)
	if len(b.Candidate.Items) > 0 && b.Candidate.BranchID != "" {
		errs = append(errs, field("/candidate", "invalid_input.field_format", map[string]any{"expected": "items or branch_id, not both"}))
	}
	if b.Read != "" && b.Read != "incremental" && b.Read != "full" {
		errs = append(errs, field("/read", "invalid_input.field_format", map[string]any{"expected": "incremental or full"}))
	}
	return append(errs, trialLimitErrors(b, lim)...)
}

// trialLimitErrors are the limits the request asks for that are over the caps of the server.
func trialLimitErrors(b trialStartBody, lim TrialLimits) []fieldError {
	var errs []fieldError
	for _, l := range []struct {
		name     string
		got, cap int
	}{{"max_requests", b.Limits.MaxRequests, lim.MaxRequestsCap}, {"max_records", b.Limits.MaxRecords, lim.MaxRecordsCap}, {"max_seconds", b.Limits.MaxSeconds, lim.MaxSecondsCap}} {
		if l.got < 0 || l.got > l.cap {
			errs = append(errs, field("/limits/"+l.name, "invalid_input.field_format", map[string]any{"expected": "a number from 1 to " + strconv.Itoa(l.cap)}))
		}
	}
	return errs
}

// startTrialIngest serves POST /v1/trial-ingests: the trial is started and its record is the answer, 202 with its address.
func (c *call) startTrialIngest() {
	svc, ok := c.trialService()
	if !ok {
		return
	}
	var body trialStartBody
	if !c.readIdempotent(&body) {
		return
	}
	if errs := c.trialStartErrors(body, svc.Limits()); len(errs) > 0 {
		c.fail("invalid_input.field", nil, errs...)
		return
	}
	if !c.newSight().source(body.SourceID) {
		c.notFound("source", body.SourceID)
		return
	}
	target := access.Target{Kind: "source", ID: body.SourceID}
	inspect := c.s.authz.Decide(c.subject, access.AbilityInspectSources, target).Allowed
	run := c.s.authz.Decide(c.subject, access.AbilityRunSources, target).Allowed
	if !inspect && !run {
		c.failRole(access.AbilityInspectSources, "try an ingestion of a source", nil)
		return
	}
	in := TrialStartInput{Actor: c.subject.ID, KG: body.KG, SourceID: body.SourceID, Read: body.Read, CanInspect: inspect,
		Ask: TrialAsk{MaxRequests: body.Limits.MaxRequests, MaxRecords: body.Limits.MaxRecords, MaxSeconds: body.Limits.MaxSeconds}}
	if in.Read == "" {
		in.Read = "incremental"
	}
	if body.Candidate.BranchID != "" {
		in.BranchID = body.Candidate.BranchID
		if in.Items, ok = c.branchCandidate(body.Candidate.BranchID); !ok {
			return
		}
	} else {
		in.Items = itemInputs(body.Candidate.Items)
	}
	t, err := svc.Start(c.r.Context(), in, ItemsWho{ID: c.subject.ID, AllowConnection: run})
	if err != nil {
		c.trialError(err, body.KG, body.SourceID)
		return
	}
	c.audit("trial_ingest_started", "trial_id", kernel.TrialRef(t.ID), "kg", t.KG, "source_id", t.SourceID, "read", t.Read, "candidate_hash", trialCandidateHash(t), "change_class", trialChangeClass(t))
	c.w.Header().Set("Location", "/v1/trial-ingests/"+kernel.TrialRef(t.ID))
	data, meta := c.trialAnswer(t)
	c.accepted(data, meta)
}

// branchCandidate reads a branch as it would be if it were merged now: the items it adds, changes and removes, to lay over the head. A branch that
// conflicts with the head is refused as a proposal that is blocked is. Only sources and mappings are read; the other kinds are not part of what a run reads.
func (c *call) branchCandidate(id string) ([]ItemInput, bool) {
	ch, ok := c.changes()
	if !ok {
		return nil, false
	}
	b, err := ch.Svc.Branch(c.r.Context(), id)
	if err != nil {
		c.changesFailed(err)
		return nil, false
	}
	if rep, err := ch.Svc.Conflicts(c.r.Context(), id, ch.Check); err != nil {
		c.changesFailed(err)
		return nil, false
	} else if len(rep.Conflicts) > 0 {
		c.fail("blocked.proposal", map[string]any{"blockers": []string{"conflicts"}, "conflicts": conflictViews(rep.Conflicts),
			"message": "the proposal conflicts with what the main line holds now (see conflicts): write the change again on the newest set"})
		return nil, false
	}
	var items []ItemInput
	for _, e := range b.Entries {
		if e.Kind == kindSource || e.Kind == kindMapping {
			items = append(items, ItemInput{ItemID: e.ItemID, Kind: e.Kind, Name: e.Name, Body: e.Body, Remove: e.Op == definitions.OpRemove})
		}
	}
	if len(items) == 0 {
		c.fail("invalid_input.field", nil, field("/candidate/branch_id", "invalid_input.field_format", map[string]any{"expected": "a branch that changes a source or a mapping"}))
		return nil, false
	}
	return items, true
}

// trialError answers a refusal of the service of the trials.
func (c *call) trialError(err error, kg, source string) {
	var (
		busy *TrialBusy
		open *TrialRunOpen
		off  *TrialWorkspaceOff
	)
	switch {
	case errors.As(err, &busy):
		c.fail("rate_limited.concurrency", map[string]any{"what": "trial_ingests", "reason": busy.What, "limit": busy.Limit})
	case errors.As(err, &open):
		c.fail("conflict.ingest_run_open", map[string]any{"run_id": kernel.RunRef(open.RunNo)})
	case errors.As(err, &off):
		c.fail("server.unavailable", map[string]any{"reason": "trial_workspace"})
	case isItemsError(err):
		c.itemsError(err)
	default:
		c.ingestError(err, ingestRef{kg: kg, source: source})
	}
}

// trialByIDError answers an error of a call about one trial the path names: a trial that is not there is a trial that does not exist, said as such (and not as a
// source, which is what the service of the runs says of a missing thing it knows no better of).
func (c *call) trialByIDError(err error, id string) {
	if kernel.CodeOf(err) == kernel.CodeNotFound {
		c.notFound("trial-ingest", id)
		return
	}
	c.trialError(err, "", "")
}

// trialNumber reads the number of a trial from its id in the path (T-000003, ADR-0253); a word that is no id of a trial names no trial.
func (c *call) trialNumber(text string) (int64, bool) {
	no, ok := kernel.ParseTrialRef(text)
	if !ok {
		c.fail("not_found.resource", map[string]any{"resource": "trial-ingest", "id": text,
			"fix": "A trial is named by its id, T- and six digits (for example T-000003), as GET /v1/trial-ingests gives it; a bare number or any other form names no trial."})
		return 0, false
	}
	return no, true
}

// mayReadTrial says whether the caller reads the trial: the one who started it, or an admin. The samples of a trial are the one who started it only.
func (c *call) mayReadTrial(t TrialIngest) (reads, samples bool) {
	if t.CreatedBy == c.subject.ID {
		return true, true
	}
	return slices.Contains(c.subject.Roles, access.RoleAdmin), false
}

func (c *call) trialAnswer(t TrialIngest) (map[string]any, map[string]any) {
	_, samples := c.mayReadTrial(t)
	id := strconv.FormatInt(t.ID, 10)
	cancel := c.abilityHint("cancel", access.AbilityEditDefinitions, "trial-ingest", id, !slicesOver(t.Stage))
	return c.trialOut(t, samples, c.trialOverlaps(t)), map[string]any{"allowed_actions": []allowedAction{cancel}}
}

func slicesOver(stage string) bool {
	return stage == "succeeded" || stage == "failed" || stage == "canceled"
}

func raw(v json.RawMessage) any {
	if len(v) == 0 {
		return nil
	}
	return v
}

// trialView is the trial as the contract has it.
func trialView(t TrialIngest, samples bool, ov overlapsShown) map[string]any {
	var ended any
	if !t.EndedAt.IsZero() {
		ended = timeText(t.EndedAt)
	}
	var sm any
	if samples {
		sm = raw(t.Samples)
	}
	report, warnings := trialReport(t.Report, samples)
	return map[string]any{"id": kernel.TrialRef(t.ID), "kg": t.KG, "source_id": t.SourceID, "stage": t.Stage, "read": t.Read, "created_by": t.CreatedBy,
		"candidate": raw(t.Candidate), "limits": raw(t.Limits), "used": raw(t.Used), "report": report, "guard": raw(t.Guard), "reads": raw(t.Reads), "end": raw(t.End), "warnings": warnings, "times": raw(t.Times),
		"samples": sm, "possible_overlaps": ov.items, "possible_overlaps_total": ov.total, "possible_overlaps_truncated": ov.truncated, "possible_overlaps_hidden_total": ov.hidden,
		"cancel_asked": t.CancelAsked,
		"started_at":   timeText(t.StartedAt), "ended_at": ended, "expires_at": timeText(t.ExpiresAt)}
}

func trialCandidateHash(t TrialIngest) string { return candidateField(t, "content_hash") }
func trialChangeClass(t TrialIngest) string   { return candidateField(t, "change_class") }

func candidateField(t TrialIngest, key string) string {
	var m map[string]any
	if json.Unmarshal(t.Candidate, &m) != nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func (c *call) getTrialIngest() {
	svc, ok := c.trialService()
	if !ok {
		return
	}
	no, ok := c.trialNumber(c.r.PathValue("trial_id"))
	if !ok {
		return
	}
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	t, err := svc.Get(c.r.Context(), no)
	if err != nil {
		c.trialByIDError(err, c.r.PathValue("trial_id"))
		return
	}
	if reads, _ := c.mayReadTrial(t); !reads {
		c.notFound("trial-ingest", c.r.PathValue("trial_id"))
		return
	}
	data, meta := c.trialAnswer(t)
	if c.notModified(tagOf(data)) {
		return
	}
	c.ok(data, meta)
}

// trialListDef is what the list of trials may be filtered, sorted and cut by: newest first unless a sort says otherwise.
var trialListDef = &listDef{
	filters:   map[string][]string{"source_id": {"equals"}, "stage": opsEqIn},
	sorts:     []string{"id", "started_at", "stage", "source_id"},
	defSort:   []string{"-id"},
	outFields: []string{"id", "kg", "kg_alias", "source_id", "stage", "read", "created_by", "candidate", "limits", "used", "report", "guard", "reads", "end", "warnings", "times", "possible_overlaps", "possible_overlaps_total", "possible_overlaps_truncated", "possible_overlaps_hidden_total", "cancel_asked", "started_at", "ended_at", "expires_at"},
}

// trialCursorGeneration is the generation the cursor of the list of trials is issued at.
const trialCursorGeneration = "trial-ingests"

// listTrialIngests serves GET /v1/trial-ingests: the trials of the caller, or every trial for an admin, newest first unless sorted. The trials kept are few (a
// trial is let go a day after it started), so the page is cut from the list in memory.
func (c *call) listTrialIngests() {
	svc, ok := c.trialService()
	if !ok {
		return
	}
	lq, fail := parseListQuery(c.r.URL.Query(), trialListDef)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	f := TrialListFilter{Limit: 100}
	if !slices.Contains(c.subject.Roles, access.RoleAdmin) {
		f.CreatedBy = c.subject.ID
	}
	trials, err := svc.List(c.r.Context(), f)
	if err != nil {
		c.trialError(err, "", "")
		return
	}
	def := &listDef{filters: trialListDef.filters, sorts: trialListDef.sorts, defSort: trialListDef.defSort, outFields: trialListDef.outFields}
	for _, t := range trials {
		def.rows = append(def.rows, row{id: fmt.Sprintf("%020d", t.ID), out: c.trialOut(t, false, countOnly(t)), vals: map[string]any{
			"id": int(t.ID), "started_at": timeText(t.StartedAt), "stage": t.Stage, "source_id": t.SourceID}})
	}
	pg, fail, cerr := def.run(lq, trialCursorGeneration)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	if cerr != cursorOK {
		c.fail("invalid_input.cursor_invalid", nil)
		return
	}
	items := pg.items
	if items == nil {
		items = []map[string]any{}
	}
	var next any
	if pg.next != "" {
		next = pg.next
	}
	c.listOK(bodyETag, items, map[string]any{"result_complete": c.pagedComplete(pg.total, len(items), next, false, nil)})
}

func (c *call) cancelTrialIngest() {
	svc, ok := c.trialService()
	if !ok {
		return
	}
	text, ok := c.actionID("trial_action", "cancel")
	if !ok {
		return
	}
	no, ok := c.trialNumber(text)
	if !ok {
		return
	}
	t, err := svc.Get(c.r.Context(), no)
	if err != nil {
		c.trialByIDError(err, text)
		return
	}
	if reads, _ := c.mayReadTrial(t); !reads {
		c.notFound("trial-ingest", text)
		return
	}
	if !c.readIdempotent(&struct{}{}) {
		return
	}
	if t, err = svc.Cancel(c.r.Context(), no); err != nil {
		c.trialByIDError(err, text)
		return
	}
	c.audit("trial_ingest_canceled", "trial_id", kernel.TrialRef(no), "source_id", t.SourceID)
	c.w.Header().Set("Location", "/v1/trial-ingests/"+text)
	data, meta := c.trialAnswer(t)
	c.accepted(data, meta)
}
