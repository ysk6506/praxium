package mcpapi

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// The thing the tools read that the use case of the KG (core.kgread) does not hold: the saved queries. It is a port, so this unit knows no database; the
// composition root gives the adapter that runs them (ADR-0190). It answers with the problem of the catalogue when it refuses, the same one the REST routes
// say (kgread.QueryProblemOf). The built-in reads, the reachable set among them, are the use case's (ADR-0198).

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
