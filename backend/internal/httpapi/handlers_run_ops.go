package httpapi

import (
	"context"
	"slices"

	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What an operator does to the runs and the sources besides starting and cancelling (ADR-0254 decision 6): a run is run again, a source is paused and resumed, and
// the breaker of a source that failed again and again is reset.

// BreakerResetter is what the service of the runs may also do: let a source that its breaker cut off be reached again at once.
type BreakerResetter interface {
	// ResetBreaker closes the breaker of the source and says whether it was open.
	ResetBreaker(source string) bool
}

// SourceHeldBook is what the holds may also say: whether a source is on hold, for whatever reason.
type SourceHeldBook interface {
	Held(source string) bool
}

// pauseKey is the key a pause of a source is kept under in the holds. It starts with a character a secret id cannot start with, so no secret holds or lets go of a pause.
func pauseKey(source string) string { return "~pause:" + source }

type rerunBody struct {
	Accept []string `json:"accept"`
	Read   string   `json:"read"`
}

// rerunTarget reads the run to run again and the body of the request, and refuses a run that is not there, is not seen by the caller or is not over.
func (c *call) rerunTarget(svc IngestService, text string) (ingestsvc.Run, rerunBody, bool) {
	no, ok := c.runNumber(text)
	if !ok {
		return ingestsvc.Run{}, rerunBody{}, false
	}
	run, err := svc.Get(c.r.Context(), no)
	if err != nil {
		c.ingestError(err, ingestRef{run: text})
		return ingestsvc.Run{}, rerunBody{}, false
	}
	if !c.newSight().run(run) {
		c.notFound("sync-run", text)
		return ingestsvc.Run{}, rerunBody{}, false
	}
	var body rerunBody
	if !c.readIdempotent(&body) {
		return ingestsvc.Run{}, rerunBody{}, false
	}
	if !ingestsvc.StageOver(run.Stage) {
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "sync-run", "id": text, "stage": run.Stage, "message": "the run is not over, so it cannot be run again"})
		return ingestsvc.Run{}, rerunBody{}, false
	}
	if body.Read != "" && body.Read != "full" && body.Read != "incremental" {
		c.fail("invalid_input.field", nil, field("/read", "invalid_input.field_format", map[string]any{"expected": "incremental or full"}))
		return ingestsvc.Run{}, rerunBody{}, false
	}
	return run, body, true
}

// rerunSyncRun serves POST /v1/sync-runs/{run_id}:rerun: a run that is over is run again with the same KG, source and way of applying. The new run is a run of its
// own (its Location); what the first run was told to accept is not carried over, a run again says it.
func (c *call) rerunSyncRun() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	text, ok := c.actionID("run_action", "rerun")
	if !ok {
		return
	}
	run, body, ok := c.rerunTarget(svc, text)
	if !ok {
		return
	}
	start := syncRunStartBody{KG: run.KG, Source: run.Source, Accept: body.Accept, Read: body.Read}
	if run.ApplyMode == ingestsvc.ApplyAfterConfirmation {
		start.Apply = "after_review"
	}
	started, ok := c.beginRun(svc, start)
	if !ok {
		return
	}
	c.audit("sync_run_rerun", "run_id", kernel.RunRef(started), "rerun_of", text, "kg", run.KG, "source_id", run.Source)
	c.answerStarted(svc, started, map[string]any{"rerun_of": text})
}

type pauseBody struct {
	Reason string `json:"reason"`
}

// sourcePaused says whether the source is paused by this API (its pause is a hold under the key of the pause).
func (c *call) sourcePaused(id string) bool {
	if c.s.holds == nil {
		return false
	}
	by, err := c.s.holds.HeldBy(c.r.Context(), pauseKey(id))
	return err == nil && slices.Contains(by, id)
}

// sourceStateRefused answers an action that the state of the source does not allow, with the reason in the sentence: the hint of the action said no.
func (c *call) sourceStateRefused(id, reason, message, fix string) {
	c.fail("conflict.state_not_allowed", map[string]any{"resource": "source", "id": id, "reason": reason, "message": message, "fix": fix})
}

// holdsOfSources finds the holds and the service of the runs for the actions on a source, and the source of the path.
func (c *call) sourceControl(verb string) (id string, svc IngestService, ok bool) {
	if svc, ok = c.ingestService(); !ok {
		return "", nil, false
	}
	if c.s.holds == nil {
		c.fail("server.unavailable", map[string]any{"reason": "holds_not_kept"})
		return "", nil, false
	}
	if id, ok = c.actionID("source_action", verb); !ok {
		return "", nil, false
	}
	if _, err := svc.Source(c.r.Context(), id); err != nil {
		c.ingestError(err, ingestRef{source: id})
		return "", nil, false
	}
	if !c.newSight().source(id) {
		c.notFound("source", id)
		return "", nil, false
	}
	return id, svc, true
}

// pauseSource serves POST /v1/sources/{source_id}:pause: the source starts no run, by hand or by its schedule, until it is resumed, and the runs it has going on are asked to stop.
func (c *call) pauseSource() {
	id, svc, ok := c.sourceControl("pause")
	if !ok {
		return
	}
	var body pauseBody
	if !c.readIdempotent(&body) {
		return
	}
	if c.sourcePaused(id) {
		c.sourceStateRefused(id, "already_paused", "The source is paused already.", "Resume it with POST /v1/sources/{source_id}:resume if it should run.")
		return
	}
	if err := c.s.holds.Hold(c.r.Context(), c.subject, pauseKey(id), []string{id}, body.Reason); err != nil {
		c.s.log.Error("a source could not be paused", "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", nil)
		return
	}
	canceled := c.cancelOpenRuns(svc, id)
	c.audit("source_paused", "source_id", id, "runs_canceled", len(canceled))
	c.answerSource(svc, id, map[string]any{"runs_cancel_asked": nonNilStrings(canceled)})
}

// cancelOpenRuns asks the runs of the source that are not over to stop and says their ids.
func (c *call) cancelOpenRuns(svc IngestService, source string) []string {
	var out []string
	page, err := svc.List(c.r.Context(), ingestsvc.Filter{Source: source, Limit: 100})
	if err != nil {
		return out
	}
	for _, r := range page.Runs {
		if ingestsvc.StageOver(r.Stage) {
			continue
		}
		if svc.Cancel(c.r.Context(), r.ID) == nil {
			out = append(out, kernel.RunRef(r.ID))
		}
	}
	return out
}

// resumeSource serves POST /v1/sources/{source_id}:resume: the pause is lifted. A hold that a secret put on the source stays: it is lifted with the secret.
func (c *call) resumeSource() {
	id, svc, ok := c.sourceControl("resume")
	if !ok || !c.readIdempotent(&struct{}{}) {
		return
	}
	if !c.sourcePaused(id) {
		c.sourceStateRefused(id, "not_paused", "The source is not paused, so there is nothing to resume.", "Read the source: paused says whether it is, and held says whether any hold (a secret's too) keeps it from running.")
		return
	}
	if _, err := c.s.holds.Release(c.r.Context(), c.subject, pauseKey(id)); err != nil {
		c.s.log.Error("a source could not be resumed", "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", nil)
		return
	}
	c.audit("source_resumed", "source_id", id)
	c.answerSource(svc, id, nil)
}

// resetSourceBreaker serves POST /v1/sources/{source_id}:reset-breaker.
func (c *call) resetSourceBreaker() {
	id, svc, ok := c.sourceControl("reset-breaker")
	if !ok || !c.readIdempotent(&struct{}{}) {
		return
	}
	r, can := svc.(BreakerResetter)
	if !can {
		c.featureOff(featureIngest)
		return
	}
	if info, err := svc.Source(c.r.Context(), id); err == nil && info.BreakerUntil.IsZero() {
		c.sourceStateRefused(id, "breaker_closed", "The breaker of the source is closed, so there is nothing to reset.", "Read the source: breaker_open_until says until when its breaker is open, and is null while it is closed.")
		return
	}
	was := r.ResetBreaker(id)
	c.audit("source_breaker_reset", "source_id", id, "was_open", was)
	c.answerSource(svc, id, map[string]any{"breaker_was_open": was})
}

// answerSource says the source as it is now, with what the action did in the meta.
func (c *call) answerSource(svc IngestService, id string, extra map[string]any) {
	source, err := svc.Source(c.r.Context(), id)
	if err != nil {
		c.ingestError(err, ingestRef{source: id})
		return
	}
	view := c.sourceOut(source)
	c.addSourceControl(view, id)
	meta := map[string]any{"allowed_actions": c.sourceActions(id, view, source)}
	for k, v := range extra {
		meta[k] = v
	}
	c.ok(view, meta)
}

// sourceActions are the actions an operator may take on a source now: start, pause (while it is not paused), resume (while it is), and reset the breaker (while it is
// open). A person who may not run sources is told so by the reason of each entry, as for the actions of a run. The view is the one addSourceControl filled.
func (c *call) sourceActions(id string, view map[string]any, source ingestsvc.SourceInfo) []allowedAction {
	paused, _ := view["paused"].(bool)
	return []allowedAction{
		c.ingestAction("start", "source", id, c.sourceStartable(id)),
		c.ingestAction("pause", "source", id, !paused),
		c.ingestAction("resume", "source", id, paused),
		c.ingestAction("reset-breaker", "source", id, !source.BreakerUntil.IsZero()),
	}
}

// StartRefuser is what the service of the runs may also say: why a start would be refused now, from the same checks a start makes, so that the actions a read lists do not
// say yes to what the start refuses.
type StartRefuser interface {
	// SourceStartRefusal is why a start of the source is refused for its own sake (disabled, on hold, outside its windows, its breaker open, a run that is not over); nil when none.
	SourceStartRefusal(ctx context.Context, source string) error
	// KGStartRefusal is why a start in the KG is refused for its sake (a move to the hash key, a deletion, an apply half done); nil when none.
	KGStartRefusal(ctx context.Context, kg string) error
}

// sourceStartable says whether a start of the source is accepted now, as far as the source goes.
func (c *call) sourceStartable(id string) bool {
	r, ok := c.s.ingest.(StartRefuser)
	return !ok || r.SourceStartRefusal(c.r.Context(), id) == nil
}

// rerunnable says whether the run of the source in the KG may be run again now: the source and the KG would take a start.
func (c *call) rerunnable(source, kg string) bool {
	r, ok := c.s.ingest.(StartRefuser)
	return !ok || (r.SourceStartRefusal(c.r.Context(), source) == nil && r.KGStartRefusal(c.r.Context(), kg) == nil)
}

// addSourceControl puts what an operator did to a source into its view: paused (the pause of this API) and held (any hold, a leaked secret's included).
func (c *call) addSourceControl(view map[string]any, id string) {
	view["paused"], view["held"] = false, false
	if c.s.holds == nil {
		return
	}
	if by, err := c.s.holds.HeldBy(c.r.Context(), pauseKey(id)); err == nil && slices.Contains(by, id) {
		view["paused"] = true
	}
	if b, ok := c.s.holds.(SourceHeldBook); ok {
		view["held"] = b.Held(id)
	} else {
		view["held"] = view["paused"]
	}
}
