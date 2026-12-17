package httpapi

import (
	"encoding/json"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// How a saved query and its problems are shown in an answer.

func queryProblemViews(ps []QueryProblem) []map[string]any { return kgread.QueryProblemViews(ps) }

func queryColumnViews(cs []QueryColumn) []map[string]any {
	out := make([]map[string]any, 0, len(cs))
	for _, c := range cs {
		out = append(out, map[string]any{"name": c.Name, "type": c.Type})
	}
	return out
}

// savedQueryView is a saved query as an answer shows it: the definition as it was written, then what the server worked out.
func (c *call) savedQueryView(s SavedQueryInfo) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(s.Doc, &out)
	out["tool_name"], out["revision"], out["columns"], out["min_grade"] = s.ToolName, s.Revision, queryColumnViews(s.Columns), textOrNil(s.MinGrade)
	out["status"], out["problems"] = s.Status, queryProblemViews(s.Problems)
	out["estimate"] = map[string]any{"cost": s.CostEst, "rows": s.RowsEst}
	out["checked_kg"], out["checked_at"] = s.CheckedKG, s.CheckedAt.UTC().Format(time.RFC3339)
	c.putKG(out, "checked_kg")
	out["created_by"], out["created_at"] = s.CreatedBy, s.CreatedAt.UTC().Format(time.RFC3339)
	out["updated_by"], out["updated_at"] = s.UpdatedBy, s.UpdatedAt.UTC().Format(time.RFC3339)
	return out
}

func (c *call) savedQueryList(items []SavedQueryInfo) *listDef {
	d := &listDef{
		filters: map[string][]string{"id": opsText, "status": opsEqIn, "min_grade": opsEqIn},
		sorts:   []string{"id", "updated_at"}, defSort: []string{"id"},
	}
	for _, s := range items {
		d.rows = append(d.rows, row{id: s.ID, out: c.savedQueryView(s), vals: map[string]any{"id": s.ID, "status": s.Status, "min_grade": s.MinGrade,
			"updated_at": s.UpdatedAt.UTC().Format(time.RFC3339)}})
	}
	return finishFields(d, "id", "title", "description", "sql", "params", "limits", "expose", "engine", "tool_name", "revision", "columns", "min_grade", "status",
		"problems", "estimate", "checked_kg", "checked_kg_alias", "checked_at", "created_by", "created_at", "updated_by", "updated_at")
}

func (c *call) edgeDefinitionView(e EdgeDefinitionInfo) map[string]any {
	kgs := make([]map[string]any, 0, len(e.KGs))
	for _, k := range e.KGs {
		m := map[string]any{"kg": k.KG, "state": k.State, "min_grade": textOrNil(k.MinGrade), "reason": textOrNil(k.Reason), "checked_at": k.CheckedAt.UTC().Format(time.RFC3339)}
		c.putKG(m, "kg")
		kgs = append(kgs, m)
	}
	return map[string]any{"id": e.ID, "title": e.Title, "description": e.Description, "sql": e.SQL, "view": e.View, "revision": e.Revision, "item_id": e.ItemID,
		"content_hash": e.ContentHash, "kgs": kgs}
}

func (c *call) edgeDefinitionList(items []EdgeDefinitionInfo) *listDef {
	d := &listDef{filters: map[string][]string{"id": opsText}, sorts: []string{"id"}, defSort: []string{"id"}}
	for _, e := range items {
		d.rows = append(d.rows, row{id: e.ID, out: c.edgeDefinitionView(e), vals: map[string]any{"id": e.ID}})
	}
	return finishFields(d, "id", "title", "description", "sql", "view", "revision", "item_id", "content_hash", "kgs")
}
