package main

import (
	"context"
	"log/slog"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/mcpapi"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
	"github.com/ysk6506/praxium/backend/internal/savedquery"
)

// The two ports of the MCP tools that need the executor of the queries (ADR-0190): the read of the reachable set and the saved queries that are
// offered as tools. The desk of the queries is what runs them, in the role of the grade of the caller, on the channel of an agent (200 rows, 10 seconds);
// a refusal becomes the code of the catalogue the REST routes of the same queries say (kgread.QueryProblemOf).

// mcpDesk gives the ports over the desk of the queries.
type mcpDesk struct {
	q   *queryDesk
	log *slog.Logger
	// reads gives the use case of the KG, which judges the grants of the caller and the cap of the MCP interface (ADR-0194).
	reads func() *kgread.Service
}

var (
	_ mcpapi.Graph   = (*mcpDesk)(nil)
	_ mcpapi.Queries = (*mcpDesk)(nil)
)

// agent is who asks, as the executor judges: an account that is never a person with the ability of a free-form query. The grade is the highest the
// grants of the account give for every type of the KG, kept under the cap of the MCP interface (-mcp-max-sensitivity); an account that reads no type whole
// runs no query, and one whose grants cannot be read runs none either (ADR-0194).
func (d *mcpDesk) agent(ctx context.Context, who access.Subject, kg string) (queryexec.Caller, model.Sensitivity, *kgread.Problem) {
	caller := queryexec.Caller{Account: who.ID}
	grade, ok, p := d.reads().QueryGrade(ctx, who, kg)
	if p != nil {
		return caller, "", p
	}
	if !ok {
		return caller, "", &kgread.Problem{Code: "permission.not_in_scope", Params: map[string]any{"reason": "no_whole_read", "kg": kg}}
	}
	return caller, grade, nil
}

// refused turns an error of the executor or of the saved queries into the problem, and logs the one that no code names.
func (d *mcpDesk) refused(err error, resource, id, kg string) *kgread.Problem {
	p, known := kgread.QueryProblemOf(queryRefusal(err), resource, id, kg)
	if !known {
		d.log.Error("a tool of the queries failed", slog.String("error", err.Error()))
	}
	return p
}

func (d *mcpDesk) Reachable(ctx context.Context, who access.Subject, in mcpapi.ReachInput) (mcpapi.ReachAnswer, *kgread.Problem) {
	caller, grade, denied := d.agent(ctx, who, in.KG)
	if denied != nil {
		return mcpapi.ReachAnswer{}, denied
	}
	reach := queryexec.Reach{Caller: caller, Channel: queryexec.ChannelMCP, Grade: grade, Ref: in.ObjectID, Edges: in.LinkTypes, Direction: in.Direction,
		MaxDepth: in.MaxDepth, MaxNodes: in.MaxNodes}
	if bad := reach.Check(); bad != nil {
		return mcpapi.ReachAnswer{}, &kgread.Problem{Code: "invalid_input.field", Fields: []kgread.FieldError{{Pointer: "/" + bad.Field, Code: "invalid_input.field_format",
			Params: map[string]any{"expected": bad.Reason}}}}
	}
	no, err := d.q.svc.KGNo(ctx, in.KG)
	if err != nil {
		return mcpapi.ReachAnswer{}, d.refused(err, "kg", in.KG, in.KG)
	}
	reach.KGNo = no
	res, found, err := d.q.exec.Reachable(ctx, reach)
	if err != nil {
		return mcpapi.ReachAnswer{}, d.refused(err, "kg", in.KG, in.KG)
	}
	if !found {
		return mcpapi.ReachAnswer{}, kgread.NotFound("object", in.ObjectID)
	}
	ans := mcpapi.ReachAnswer{Truncated: res.Truncated, Generation: res.Generation, ChangeSeq: res.ChangeSeq}
	for _, row := range res.Rows {
		ans.Items = append(ans.Items, mcpapi.ReachItem{ObjectID: text(row[0]), ObjectType: text(row[1]), DisplayName: text(row[2]), Depth: int(whole(row[3]))})
	}
	return ans, nil
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

func whole(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int32:
		return int64(x)
	case int:
		return int64(x)
	case float64:
		return int64(x)
	}
	return 0
}

// QueryTools lists the saved queries whose expose has mcp, in the order of their ids. A query that is broken stays in the list, so that the list
// changes with a definition and not with the state of a check (REQ-598); calling it says that it is broken.
func (d *mcpDesk) QueryTools(ctx context.Context) ([]mcpapi.QueryTool, error) {
	recs, err := d.q.svc.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []mcpapi.QueryTool
	for _, r := range recs {
		if !exposedToMCP(r.Doc) {
			continue
		}
		out = append(out, queryToolOf(r))
	}
	return out, nil
}

func exposedToMCP(doc savedquery.Doc) bool {
	for _, e := range doc.Expose {
		if e == savedquery.ExposeMCP {
			return true
		}
	}
	return false
}

func queryToolOf(r savedquery.Record) mcpapi.QueryTool {
	t := mcpapi.QueryTool{ID: r.Doc.ID, Name: savedquery.ToolName(r.Doc.ID), Description: r.Doc.Description}
	for _, p := range r.Doc.Params {
		t.Params = append(t.Params, mcpapi.QueryParam{Name: p.Name, Type: p.Type, Description: p.Description, Default: p.Default, Required: p.Required, Values: p.Values})
	}
	for _, c := range r.Columns {
		t.Columns = append(t.Columns, mcpapi.QueryColumn{Name: c.Name, Type: c.Type})
	}
	return t
}

func (d *mcpDesk) QueryTool(ctx context.Context, name string) (mcpapi.QueryTool, bool, error) {
	tools, err := d.QueryTools(ctx)
	if err != nil {
		return mcpapi.QueryTool{}, false, err
	}
	for _, t := range tools {
		if t.Name == name {
			return t, true, nil
		}
	}
	return mcpapi.QueryTool{}, false, nil
}

func (d *mcpDesk) RunQuery(ctx context.Context, who access.Subject, c mcpapi.QueryRun) (mcpapi.QueryAnswer, *kgread.Problem) {
	caller, grade, denied := d.agent(ctx, who, c.KG)
	if denied != nil {
		return mcpapi.QueryAnswer{}, denied
	}
	res, _, err := d.q.svc.Run(ctx, savedquery.Call{ID: c.ID, KG: c.KG, Params: c.Params, Grade: grade, Caller: caller, Channel: queryexec.ChannelMCP})
	if err != nil {
		return mcpapi.QueryAnswer{}, d.refused(err, "saved-query", c.ID, c.KG)
	}
	ans := mcpapi.QueryAnswer{Rows: res.Rows, Truncated: res.Truncated, Hint: res.Hint, Generation: res.Generation, ChangeSeq: res.ChangeSeq, ElapsedMS: res.Elapsed.Milliseconds()}
	for i, name := range res.Columns {
		col := mcpapi.QueryColumn{Name: name}
		if i < len(res.Types) {
			col.Type = res.Types[i]
		}
		ans.Columns = append(ans.Columns, col)
	}
	return ans, nil
}
