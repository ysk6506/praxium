package httpapi

import (
	"encoding/json"
	"slices"

	"github.com/ysk6506/praxium/backend/internal/definitions"
)

type changeBody struct {
	ItemID        string          `json:"item_id"`
	Kind          string          `json:"kind"`
	Name          string          `json:"name"`
	SchemaVersion int             `json:"schema_version"`
	Body          json.RawMessage `json:"body"`
	Remove        bool            `json:"remove"`
}

type editBody struct {
	ExpectVersion int64        `json:"expect_version"`
	Changes       []changeBody `json:"changes"`
	actorFields
}

// changesOf is the changes of the edit in the form the service takes.
func (b editBody) changesOf() []definitions.Change {
	out := make([]definitions.Change, len(b.Changes))
	for i, ct := range b.Changes {
		out[i] = definitions.Change{ItemID: ct.ItemID, Kind: ct.Kind, Name: ct.Name, SchemaVersion: ct.SchemaVersion, Body: []byte(ct.Body), Remove: ct.Remove}
	}
	return out
}

// branchIsAt says true when the branch is at the version the edit expects; it answers the failure and says false otherwise.
func (c *call) branchIsAt(ch *DefinitionChanges, id string, expect int64) bool {
	current, err := ch.Svc.Branch(c.r.Context(), id)
	if err != nil {
		c.changesFailed(err)
		return false
	}
	if current.Version != expect {
		c.fail("conflict.version_mismatch", map[string]any{"current_version": current.Version})
		return false
	}
	return true
}

// editBranch serves POST /v1/branches/{branch_id}/items:batch.
func (c *call) editBranch() {
	if c.r.PathValue("branch_sub") != "items:batch" {
		c.notFound("route", c.r.URL.Path)
		return
	}
	include, ok := c.getQuery([]string{"before"})
	if !ok {
		return
	}
	ch, ok := c.changes()
	if !ok {
		return
	}
	var body editBody
	if !c.readIdempotent(&body) {
		return
	}
	actor, ok := c.changeActor(body.OnBehalfOf, body.AgentRunID)
	if !ok {
		return
	}
	id := c.r.PathValue("branch_id")
	if !c.branchIsAt(ch, id, body.ExpectVersion) {
		return
	}
	changes := body.changesOf()
	if !c.checkBranchChanges(changes) {
		return
	}
	b, p, err := ch.Svc.EditBranch(c.r.Context(), definitions.EditBranchInput{BranchID: id, ExpectVersion: body.ExpectVersion, Changes: changes, Actor: actor})
	if err != nil {
		c.changesFailed(err)
		return
	}
	c.audit("definition_branch_edited", "branch_id", b.ID, "proposal_id", p.ID, "changes", len(changes), "agent_run_id", actor.RunID, "on_behalf_of", actor.OnBehalfOf)
	view := branchView(b, true)
	if slices.Contains(include, "before") && !c.addBefore(ch, b, view) {
		return
	}
	c.ok(map[string]any{"branch": view, "proposal": proposalView(p)}, c.proposalActions(ch, p, c.conflictsOf(ch, p)))
}
