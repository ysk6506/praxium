package httpapi

import (
	"encoding/json"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// The views of the routes that change the definitions: the shape of a branch, a proposal, a conflict and an impact in an answer.

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

var branchFields = []string{"branch_id", "name", "state", "origin", "base_set_no", "content_hash", "authors", "proposal_id", "restores_set_no", "version", "created_at", "updated_at", "items"}
var proposalFields = []string{"proposal_id", "branch_id", "title", "summary", "state", "origin", "created_by", "content_hash", "approvals", "close_reason", "close_note", "closed_by", "merged_set_no", "emergency_reason", "version", "created_at", "updated_at"}

func actorView(a definitions.Actor) map[string]any {
	kind := a.Kind
	if kind == "" {
		kind = definitions.ActorPerson
	}
	return map[string]any{"id": a.ID, "kind": kind, "on_behalf_of": textOrNil(a.OnBehalfOf), "agent_run_id": textOrNil(a.RunID)}
}

func entryViews(entries []definitions.BranchEntry, withBody bool) []map[string]any {
	out := make([]map[string]any, len(entries))
	for i, e := range entries {
		v := map[string]any{"item_id": e.ItemID, "op": string(e.Op), "kind": textOrNil(e.Kind), "name": textOrNil(e.Name), "schema_version": e.SchemaVersion,
			"content_hash": textOrNil(e.ContentHash), "base_content_hash": textOrNil(e.BaseHash)}
		if withBody {
			v["body"] = json.RawMessage(e.Body)
		}
		out[i] = v
	}
	return out
}

func branchView(b definitions.Branch, withBody bool) map[string]any {
	authors := make([]map[string]any, len(b.Authors))
	for i, a := range b.Authors {
		authors[i] = actorView(a)
	}
	v := map[string]any{"branch_id": b.ID, "name": b.Name, "state": string(b.State), "origin": string(b.Origin), "base_set_no": b.BaseSetNo,
		"content_hash": b.ContentHash, "authors": authors, "proposal_id": b.ProposalID, "version": b.Version,
		"restores_set_no": nil, "created_at": stamp(b.CreatedAt), "updated_at": stamp(b.UpdatedAt), "items": entryViews(b.Entries, withBody)}
	if b.RestoresSetNo != 0 {
		v["restores_set_no"] = b.RestoresSetNo
	}
	return v
}

func proposalView(p definitions.Proposal) map[string]any {
	approvals := make([]map[string]any, len(p.Approvals))
	for i, a := range p.Approvals {
		approvals[i] = map[string]any{"by": actorView(a.By), "content_hash": a.ContentHash, "at": stamp(a.At), "solo": a.Solo, "emergency": a.Emergency}
	}
	v := map[string]any{"proposal_id": p.ID, "branch_id": p.BranchID, "title": p.Title, "summary": textOrNil(p.Summary), "state": string(p.State),
		"origin": string(p.Origin), "created_by": actorView(p.CreatedBy), "content_hash": p.ContentHash, "approvals": approvals,
		"close_reason": textOrNil(string(p.CloseReason)), "close_note": textOrNil(p.CloseNote), "closed_by": textOrNil(p.ClosedBy), "merged_set_no": nil, "emergency_reason": textOrNil(p.Emergency),
		"version": p.Version, "created_at": stamp(p.CreatedAt), "updated_at": stamp(p.UpdatedAt)}
	if p.MergedSetNo != 0 {
		v["merged_set_no"] = p.MergedSetNo
	}
	return v
}

func conflictViews(list []definitions.Conflict) []map[string]any {
	out := make([]map[string]any, len(list))
	for i, cf := range list {
		out[i] = map[string]any{"class": string(cf.Class), "item_id": textOrNil(cf.ItemID), "code": cf.Code, "message": cf.Message}
	}
	return out
}

func conflictReportView(r definitions.ConflictReport) map[string]any {
	return map[string]any{"base_set_no": r.BaseSetNo, "head_set_no": r.HeadSetNo, "clear": r.Clear(), "conflicts": conflictViews(r.Conflicts)}
}

func impactViews(list []definitions.Impact) []map[string]any {
	out := make([]map[string]any, len(list))
	for i, im := range list {
		out[i] = map[string]any{"item_id": textOrNil(im.ItemID), "code": im.Code, "message": im.Message}
	}
	return out
}

// blockersOf names what stops the merge of a proposal, in the words of the design.
func blockersOf(p definitions.Proposal, rep definitions.ConflictReport) []string {
	out := []string{}
	for _, cf := range rep.Conflicts {
		switch cf.Class {
		case definitions.ConflictResult:
			out = appendOnce(out, "check_failed")
		case definitions.ConflictSameItem:
			out = appendOnce(out, "stale")
		default:
			out = appendOnce(out, "conflicts")
		}
	}
	if p.State != definitions.ProposalApproved {
		out = append(out, "approvals_missing")
	}
	return out
}

func appendOnce(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}
