package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
)

type restoreBody struct {
	Title           string `json:"title"`
	Summary         string `json:"summary"`
	DryRun          bool   `json:"dry_run"`
	EmergencyReason string `json:"emergency_reason"`
	actorFields
}

// mayRestore tells whether the caller may open a revert: an emergency revert is the admin's, any other the editor's, and a dry run
// only shows.
func (c *call) mayRestore(emergency, dryRun bool) bool {
	if emergency {
		return c.isAdmin()
	}
	return dryRun || c.subject.Holds(access.RoleEditor)
}

// restoreSet serves POST /v1/definition-sets/{set_no}/restores: the content of an earlier set comes back as a new
// proposal. What it would break blocks it and is shown; the admin may go ahead with an emergency reason.
func (c *call) restoreSet() {
	ch, ok := c.changes()
	if !ok {
		return
	}
	no, err := strconv.ParseInt(c.r.PathValue("set_no"), 10, 64)
	if err != nil || no < 1 {
		c.notFound("definition set", c.r.PathValue("set_no"))
		return
	}
	var body restoreBody
	if !c.readIdempotent(&body) {
		return
	}
	actor, ok := c.changeActor(body.OnBehalfOf, body.AgentRunID)
	if !ok {
		return
	}
	emergency := strings.TrimSpace(body.EmergencyReason)
	if !c.mayRestore(emergency != "", body.DryRun) {
		c.fail("permission.role_missing", c.deniedParams("", []string{string(access.RoleEditor), string(access.RoleAdmin)}, "an emergency revert is the admin's; any other revert is the editor's", "revert"))
		return
	}
	res, err := ch.Svc.Revert(c.r.Context(), definitions.RevertInput{RestoreInput: definitions.RestoreInput{SetNo: no, Title: body.Title,
		Summary: body.Summary, Actor: actor, Adjust: ch.Adjust}, Impact: ch.Impact, Emergency: emergency, DryRun: body.DryRun})
	if err != nil {
		c.changesFailed(err)
		return
	}
	out := map[string]any{"restores_set_no": no, "dry_run": body.DryRun, "items": entryViews(res.Entries, false), "impacts": impactViews(res.Impacts),
		"branch": nil, "proposal": nil}
	if !body.DryRun {
		out["branch"], out["proposal"] = branchView(res.Branch, false), proposalView(res.Proposal)
		c.audit("definition_revert_opened", "proposal_id", res.Proposal.ID, "restores_set_no", no, "emergency", emergency != "", "impacts", len(res.Impacts))
		c.created(out)
		return
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.writeJSON(http.StatusOK, jsonMediaType, envelope{Data: out, Meta: map[string]any{"trace_id": c.trace}})
}
