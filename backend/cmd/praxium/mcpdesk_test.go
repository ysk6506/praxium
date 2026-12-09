package main

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/savedquery"
)

// [REQ-597] The tool of a saved query takes its name from the id, its description and params from the definition and its columns from the record; a query is
// offered to MCP only when its expose says so.
func TestAQueryBecomesATool(t *testing.T) {
	rec := savedquery.Record{Doc: savedquery.Doc{ID: "servers-in-rack", Description: "Servers of a rack.", Expose: []string{"rest", "mcp"},
		Params: []savedquery.Param{{Name: "rack", Type: "string", Description: "the rack", Required: true}}},
		Columns: []savedquery.Column{{Name: "name", Type: "text"}}, CheckedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	tool := queryToolOf(rec)
	if tool.Name != "q_servers_in_rack" || tool.ID != "servers-in-rack" || tool.Description != "Servers of a rack." || len(tool.Params) != 1 || !tool.Params[0].Required ||
		len(tool.Columns) != 1 || tool.Columns[0].Type != "text" {
		t.Errorf("tool %+v", tool)
	}
	if !exposedToMCP(rec.Doc) {
		t.Error("a query with mcp in expose is offered")
	}
	rec.Doc.Expose = []string{"rest"}
	if exposedToMCP(rec.Doc) {
		t.Error("a query for REST alone is not offered to MCP")
	}
}
