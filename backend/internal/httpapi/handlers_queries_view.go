package httpapi

import (
	"encoding/json"
	"time"
)

// How a saved query and its problems are shown in an answer.

func queryFieldErrors(ps []QueryProblem) []fieldError {
	out := make([]fieldError, len(ps))
	for i, p := range ps {
		out[i] = field(p.Pointer, p.Code, queryProblemParams(p))
	}
	return out
}

func queryProblemParams(p QueryProblem) map[string]any {
	m := map[string]any{"message": p.Message}
	if p.Line > 0 {
		m["line"], m["column"] = p.Line, p.Column
	}
	if p.SQLState != "" {
		m["sqlstate"] = p.SQLState
	}
	return m
}

func queryProblemViews(ps []QueryProblem) []map[string]any {
	out := make([]map[string]any, 0, len(ps))
	for _, p := range ps {
		v := map[string]any{"pointer": p.Pointer, "code": p.Code, "message": p.Message, "severity": p.Severity}
		if p.Line > 0 {
			v["line"], v["column"] = p.Line, p.Column
		}
		if p.SQLState != "" {
			v["sqlstate"] = p.SQLState
		}
		out = append(out, v)
	}
	return out
}

func queryColumnViews(cs []QueryColumn) []map[string]any {
	out := make([]map[string]any, 0, len(cs))
	for _, c := range cs {
		out = append(out, map[string]any{"name": c.Name, "type": c.Type})
	}
	return out
}

// savedQueryView is a saved query as an answer shows it: the definition as it was written, then what the server worked out.
func savedQueryView(s SavedQueryInfo) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(s.Doc, &out)
	out["tool_name"], out["revision"], out["columns"], out["min_grade"] = s.ToolName, s.Revision, queryColumnViews(s.Columns), textOrNil(s.MinGrade)
	out["status"], out["problems"] = s.Status, queryProblemViews(s.Problems)
	out["estimate"] = map[string]any{"cost": s.CostEst, "rows": s.RowsEst}
	out["checked_kg"], out["checked_at"] = s.CheckedKG, s.CheckedAt.UTC().Format(time.RFC3339)
	out["created_by"], out["created_at"] = s.CreatedBy, s.CreatedAt.UTC().Format(time.RFC3339)
	out["updated_by"], out["updated_at"] = s.UpdatedBy, s.UpdatedAt.UTC().Format(time.RFC3339)
	return out
}

func savedQueryList(items []SavedQueryInfo) *listDef {
	d := &listDef{
		filters: map[string][]string{"id": opsText, "status": opsEqIn, "min_grade": opsEqIn},
		sorts:   []string{"id", "updated_at"}, defSort: []string{"id"},
	}
	for _, s := range items {
		d.rows = append(d.rows, row{id: s.ID, out: savedQueryView(s), vals: map[string]any{"id": s.ID, "status": s.Status, "min_grade": s.MinGrade,
			"updated_at": s.UpdatedAt.UTC().Format(time.RFC3339)}})
	}
	return finishFields(d, "id", "title", "description", "sql", "params", "limits", "expose", "engine", "tool_name", "revision", "columns", "min_grade", "status",
		"problems", "estimate", "checked_kg", "checked_at", "created_by", "created_at", "updated_by", "updated_at")
}
