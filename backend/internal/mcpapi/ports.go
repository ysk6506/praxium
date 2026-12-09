package mcpapi

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// The two things the tools read that the use case of the KG (core.kgread) does not hold: the graph function over the query executor, and the
// saved queries. They are ports, so this unit knows no database; the composition root gives the adapters that run them (ADR-0190). Each answers
// with the problem of the catalogue when it refuses, the same one the REST routes say (kgread.QueryProblemOf).

// Graph reads the objects that can be reached from an object.
type Graph interface {
	Reachable(ctx context.Context, who access.Subject, in ReachInput) (ReachAnswer, *kgread.Problem)
}

// ReachInput is a call of kg_reachable as the port takes it. Direction, MaxDepth and MaxNodes are as the caller gave them (empty and zero mean the
// defaults of the graph function).
type ReachInput struct {
	KG, ObjectID string
	LinkTypes    []string
	Direction    string
	MaxDepth     int
	MaxNodes     int
}

// ReachItem is one object that was reached, with how many edges away it is.
type ReachItem struct {
	ObjectID    string `json:"object_id"`
	ObjectType  string `json:"object_type"`
	DisplayName string `json:"display_name"`
	Depth       int    `json:"depth"`
}

// ReachAnswer is what the port gives: the objects nearest first, and whether the answer was cut (with how to narrow the call) and what the KG was.
type ReachAnswer struct {
	Items      []ReachItem
	Truncated  bool
	Generation int64
	ChangeSeq  int64
}

// Queries is the saved queries that are offered as tools (REQ-597).
type Queries interface {
	// QueryTools lists the saved queries whose expose has mcp, in the order of their ids.
	QueryTools(ctx context.Context) ([]QueryTool, error)
	// QueryTool finds one by the name of its tool.
	QueryTool(ctx context.Context, name string) (QueryTool, bool, error)
	// RunQuery runs one for the caller, in the role of the caller's grade.
	RunQuery(ctx context.Context, who access.Subject, c QueryRun) (QueryAnswer, *kgread.Problem)
}

// QueryTool is what a saved query gives to its tool: the name, the description as the person wrote it, the params that make the input, and the
// columns that were noted when it was saved, which make the output.
type QueryTool struct {
	ID          string
	Name        string
	Description string
	Params      []QueryParam
	Columns     []QueryColumn
}

// QueryParam is one param of a saved query: Type is string, integer, number, boolean or timestamp; Default and Values are JSON values.
type QueryParam struct {
	Name        string
	Type        string
	Description string
	Default     any
	Required    bool
	Values      []any
}

// QueryColumn is a column of the answer of a saved query with the type the database gave it.
type QueryColumn struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// QueryRun is a call of a saved query: which, on which KG, and the values of the params as the caller wrote them.
type QueryRun struct {
	ID     string
	KG     string
	Params map[string]any
}

// QueryAnswer is what a saved query gave: the columns, the rows, whether the answer was cut, how to narrow it, and what the KG was.
type QueryAnswer struct {
	Columns    []QueryColumn
	Rows       [][]any
	Truncated  bool
	Hint       string
	Generation int64
	ChangeSeq  int64
	ElapsedMS  int64
}
