package httpapi

import (
	"encoding/json"
	"fmt"
)

// serveRows answers a list the server makes whole on every call (a queue, the candidates of a source, the flapping groups of a window) with the one
// list machinery: the rows keep the order they were made in, and limit and cursor cut them into pages. cut says the rows are not all there are (the
// reason a window was cut); extra is the rest of meta; params are the query parameters of the route besides those of a list.
func (c *call) serveRows(rows []map[string]any, cut string, extra map[string]any, params ...string) {
	d := &listDef{cut: cut}
	for i, out := range rows {
		d.rows = append(d.rows, row{id: fmt.Sprintf("%08d", i), out: out, vals: map[string]any{}})
	}
	delete(extra, "result_complete")
	c.serveList(d, "live", bodyETag, extra, params...)
}

// rowsOfValues turns a list of values into the JSON objects they are.
func rowsOfValues(v any) []map[string]any {
	out := []map[string]any{}
	if raw, err := json.Marshal(v); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	if out == nil {
		out = []map[string]any{}
	}
	return out
}
