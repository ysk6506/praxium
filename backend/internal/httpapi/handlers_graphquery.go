package httpapi

import (
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// POST /v1/kgs/{kg}/graph-store:query (ADR-0207): a Cypher query that only reads, on the copy of the KG in FalkorDB. The graph has no access control of
// the KG, so the use case judges what the copy cannot: the caller reads the whole KG (no grant that is cut by type, and no row scope), and its grade is at
// least the highest sensitivity the graph holds. The desk behind the route writes the audit line of every run (the hash of the query, the rows, the outcome).

func graphQueryRoutes() []routeSpec {
	return []routeSpec{post("/v1/kgs/{kg}/graph-store:query", reader, (*call).graphQuery)}
}

type graphQueryBody struct {
	Query     string          `json:"query"`
	Params    json.RawMessage `json:"params"`
	MaxRows   int             `json:"max_rows"`
	TimeoutMS int             `json:"timeout_ms"`
}

// graphQuery serves POST /v1/kgs/{kg}/graph-store:query.
func (c *call) graphQuery() {
	if c.s.cypher == nil {
		c.fail("server.unavailable", map[string]any{"reason": "graph_query_not_served"})
		return
	}
	c.w.Header().Set("Cache-Control", "no-store")
	var body graphQueryBody
	if !c.readBody(&body) {
		return
	}
	params, p := kgread.CypherParams(body.Params)
	if p != nil {
		c.failProblem(p)
		return
	}
	kg := c.r.PathValue("kg")
	grade, ok := c.cypherGrade(kg)
	if !ok {
		return
	}
	req := kgread.CypherRequest{Subject: c.subject, Grade: grade, KG: kg, Query: body.Query, Params: params,
		MaxRows: body.MaxRows, TimeoutMS: body.TimeoutMS, Trace: c.trace, Channel: kgread.CypherREST}
	if p := req.Normalize(); p != nil {
		c.failProblem(p)
		return
	}
	ans, p := c.s.cypher.Cypher(c.r.Context(), req)
	if p != nil {
		c.failProblem(p)
		return
	}
	c.answerGraphQuery(ans)
}

// cypherGrade is the grade the caller reads the KG in, or the refusal: a caller that reads no type whole there has no grade a copy could be read in.
// The rule Config.QueryGrade, when the server was given one, decides instead of the grants, as it does for the queries of SQL.
func (c *call) cypherGrade(kg string) (g model.Sensitivity, ok bool) {
	if c.s.queryGrade != nil {
		return c.s.queryGrade(c.subject), true
	}
	if kg == "" {
		kg = "main"
	}
	grade, p := c.s.view().read.CypherGrade(c.r.Context(), c.subject, kg)
	if p != nil {
		c.failProblem(p)
		return "", false
	}
	return grade, true
}

// answerGraphQuery writes the rows: the columns, the rows, whether the answer was cut and the time, and in meta the graph it was read from, as its meta node
// says (which sealed version, up to which change, when it was loaded).
func (c *call) answerGraphQuery(a kgread.CypherAnswer) {
	rows := a.Rows
	if rows == nil {
		rows = [][]any{}
	}
	cols := a.Columns
	if cols == nil {
		cols = []string{}
	}
	g := a.Graph
	meta := map[string]any{
		"graph": map[string]any{"name": g.Name, "kg_version_id": textOrNil(g.KGVersionID), "applied_seq": g.AppliedSeq, "generation": g.Generation,
			"loaded_at": textOrNil(g.LoadedAt), "schema_version": g.SchemaVersion, "max_sensitivity": levelOf(g.MaxSensitivity)},
		"result_complete": map[string]any{"returned": len(rows), "truncated": a.Truncated, "reason": nil, "next_cursor": nil},
	}
	c.ok(map[string]any{"columns": cols, "rows": rows, "truncated": a.Truncated, "elapsed_ms": a.ElapsedMS}, meta)
}
