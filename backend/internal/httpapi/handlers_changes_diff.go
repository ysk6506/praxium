package httpapi

import (
	"encoding/json"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The difference a proposal makes, item by item (ADR-0225, REQ-1324): GET /v1/proposals/{id}/entries lists the items the branch of the proposal changes, each with
// the revision it started from, the revision the head holds now and what differs between the document it started from and the one the branch holds, by the
// pointer of each value. With the proposal itself (the risk and its reasons, the dry run, the candidate KG, the saved queries it may break, the check of the
// migration, the conflicts) this is what a reviewer reads before deciding; what a changed item reaches in the lineage is read by
// GET /v1/definitions-lineage?item_id=, one call for each item the list names.

var proposalChangeFields = []string{"item_id", "kind", "name", "change", "base_revision", "head_revision", "base_moved", "content_hash", "base_content_hash", "changes_count", "changes"}

// changeWords are the words for what a branch does to an item.
var changeWords = map[definitions.Op]string{definitions.OpAdd: "added", definitions.OpModify: "modified", definitions.OpRemove: "removed"}

func (c *call) listProposalChanges() {
	ch, ok := c.changes()
	if !ok {
		return
	}
	p, err := ch.Svc.Proposal(c.r.Context(), c.r.PathValue("proposal_id"))
	if err != nil {
		c.changesFailed(err)
		return
	}
	b, err := ch.Svc.Branch(c.r.Context(), p.BranchID)
	if err != nil {
		c.changesFailed(err)
		return
	}
	d := &listDef{filters: map[string][]string{"kind": opsEqIn, "change": opsEqIn, "base_moved": opsEq}, sorts: []string{"item_id", "kind", "name", "change"}, defSort: []string{"item_id"}}
	for _, e := range b.Entries {
		out, err := c.proposalChange(ch, e)
		if err != nil {
			c.changesFailed(err)
			return
		}
		d.rows = append(d.rows, row{id: e.ItemID, out: out, vals: map[string]any{"kind": e.Kind, "change": out["change"], "base_moved": boolText(out["base_moved"] == true),
			"item_id": e.ItemID, "name": e.Name}})
	}
	c.serveList(finishFields(d, proposalChangeFields...), "definitions", bodyETag, map[string]any{"proposal_id": p.ID, "proposal_content_hash": p.ContentHash})
}

func boolText(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// proposalChange is one entry of the list: the item, the revisions and the differences of the documents.
func (c *call) proposalChange(ch *DefinitionChanges, e definitions.BranchEntry) (map[string]any, error) {
	var revs []definitions.Revision
	if e.Op != definitions.OpAdd || e.BaseHash != "" {
		var err error
		if revs, err = ch.Svc.ItemHistory(c.r.Context(), e.ItemID); err != nil && kernel.CodeOf(err) != kernel.CodeNotFound {
			return nil, err
		}
	}
	base := revisionOfHash(revs, e.BaseHash)
	var baseNo, headNo any
	var before json.RawMessage
	if base != nil {
		baseNo, before = base.RevNo, base.Body
	}
	head, found, err := c.headRevision(ch, e.ItemID)
	if err != nil {
		return nil, err
	}
	if found {
		headNo = head.RevNo
	}
	changes, err := entryChanges(e, before)
	if err != nil {
		return nil, err
	}
	return map[string]any{"item_id": e.ItemID, "kind": textOrNil(e.Kind), "name": textOrNil(e.Name), "change": changeWords[e.Op], "base_revision": baseNo,
		"head_revision": headNo, "base_moved": base != nil && found && head.RevNo != base.RevNo, "content_hash": textOrNil(e.ContentHash),
		"base_content_hash": textOrNil(e.BaseHash), "changes_count": len(changes), "changes": changes}, nil
}

// revisionOfHash is the revision of a list that holds the document of the hash (nil when none does or no hash is named).
func revisionOfHash(revs []definitions.Revision, hash string) *definitions.Revision {
	var found *definitions.Revision
	for i := range revs {
		if hash != "" && revs[i].ContentHash == hash {
			found = &revs[i]
		}
	}
	return found
}

// entryChanges are the differences of the document of a branch entry from the one it was based on, by pointer; an added item, a removed item and an item with no
// document to compare are each one entry at the root.
func entryChanges(e definitions.BranchEntry, before json.RawMessage) ([]map[string]any, error) {
	root := func(op string, was, now any) []map[string]any {
		return []map[string]any{{"pointer": "", "op": op, "before": was, "after": now}}
	}
	switch {
	case e.Op == definitions.OpAdd || (e.Op != definitions.OpRemove && len(before) == 0):
		return root("add", nil, json.RawMessage(rawOrEmpty(e.Body))), nil
	case e.Op == definitions.OpRemove:
		return root("remove", rawOrNil(before), nil), nil
	}
	diff, err := diffBodies(before, e.Body)
	if err != nil {
		return nil, err
	}
	changes := make([]map[string]any, 0, len(diff))
	for _, x := range diff {
		changes = append(changes, map[string]any{"pointer": x.Pointer, "op": x.Op, "before": x.Before, "after": x.After})
	}
	sort.SliceStable(changes, func(i, j int) bool { return changes[i]["pointer"].(string) < changes[j]["pointer"].(string) })
	return changes, nil
}

func rawOrNil(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return b
}
