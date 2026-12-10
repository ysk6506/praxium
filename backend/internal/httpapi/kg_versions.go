package httpapi

import (
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The versions of a KG and the difference of two of them (ADR-0009 decision 3, rest-api-resources-graph.md 1-1, REQ-130). A
// version is sealed and never changes, so the difference of two of them does not either; it is read in pages, in the order of the
// objects by id and then the links by id.

func versionRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/kgs/{kg}/graph-versions", reader, (*call).versionList),
		get("/v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}", reader, budgeted((*call).versionDiff)),
	}
}

// versionView is the JSON of one sealed version. The change number it was sealed at, the chain of its inputs and the hash of the whole graph change with
// every change of the KG, hidden ones too, so they are said to a caller that reads the KG whole alone (ADR-0217); a caller cut by type or by row reads a version
// by its id and its number, as before.
func versionView(v graph.Version, whole bool) map[string]any {
	var prev any
	if !v.Prev.IsZero() {
		prev = v.Prev.String()
	}
	out := map[string]any{
		"kg_version_id": v.ID.String(), "no": v.No, "previous_kg_version_id": prev, "generation": v.Generation,
		"definition_set":   v.DefinitionSetHash.String(),
		"executor_version": v.EngineVersion, "hash_rule_version": v.HashRuleVersion, "seal_kind": string(v.Kind),
		"created_at": v.SealedAt.UTC().Format("2006-01-02T15:04:05Z"),
	}
	if whole {
		out["change_seq"], out["input_digest"], out["graph_hash"] = v.SealedSeq, v.InputDigest.String(), v.GraphHash.String()
	}
	return out
}

// versionList serves GET /v1/kgs/{kg}/graph-versions: the sealed versions, oldest first, in pages.
func (c *call) versionList() {
	if !c.graphReady() {
		return
	}
	def := &listDef{defSort: []string{"no"}, filters: map[string][]string{"seal_kind": {"equals", "in"}}}
	_, versions, p := c.v().read.Versions(c.r.Context(), c.request())
	if p != nil {
		c.failProblem(p)
		return
	}
	whole, p := c.v().read.WholeKG(c.r.Context(), c.request())
	if p != nil {
		c.failProblem(p)
		return
	}
	for _, v := range versions {
		def.rows = append(def.rows, row{id: v.ID.String(), vals: map[string]any{"no": v.No, "seal_kind": string(v.Kind)}, out: versionView(v, whole)})
	}
	lq, fail := parseListQuery(c.r.URL.Query(), def)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	pg, fail, cerr := def.run(lq, "graph-versions")
	if fail != nil || cerr != cursorOK {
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
	c.kgOK(items, map[string]any{"result_complete": map[string]any{
		"total": pg.total, "returned": len(items), "truncated": false, "reason": nil, "next_cursor": next}})
}

// versionDiff serves GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}.
func (c *call) versionDiff() {
	if !c.graphReady() {
		return
	}
	def := &listDef{filters: map[string][]string{"entity": {"equals"}, "type": {"equals"}, "change_kind": {"in", "equals"}}}
	lq, fail := parseListQuery(c.r.URL.Query(), def, "shape")
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	in := query.DiffInput{Common: query.Common{KG: c.r.PathValue("kg"), Limit: lq.limit, Cursor: lq.cursor, Shape: query.ShapeItems},
		From: c.r.PathValue("from_kg_version_id"), To: c.r.PathValue("to_kg_version_id")}
	if shape := lq.others["shape"]; shape != "" {
		in.Shape = shape
	}
	for _, cond := range lq.filters {
		switch cond.field {
		case "entity":
			in.Entity = cond.values[0]
		case "type":
			in.Type = cond.values[0]
		case "change_kind":
			in.Changes = append(in.Changes, cond.values...)
		}
	}
	ans, p := c.v().read.Diff(c.r.Context(), c.request(), in)
	answerRead(c, "diff", ans, p)
}
