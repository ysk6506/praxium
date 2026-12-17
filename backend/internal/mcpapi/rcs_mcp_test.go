package mcpapi

import (
	"strings"
	"testing"
)

// [REQ-1861] The MCP tools answer the one list shape of the REST routes: the rows are data[], and what rides beside them (the counts per type, the
// object a walk starts from) is in meta.
func TestRcsMCPToolsAnswerDataRowsAndMeta(t *testing.T) {
	w := newReadWorld(t)
	rg := readRig(t, w)

	sc, isErr, text := callTool(t, rg, "kg_find", map[string]any{"object_type": "Rack", "limit": 2})
	if isErr {
		t.Fatalf("kg_find: %s", text)
	}
	rows, ok := sc["data"].([]any)
	meta, _ := sc["meta"].(map[string]any)
	if !ok || len(rows) != 2 || meta["next_cursor"] == nil {
		t.Fatalf("kg_find is data[] and meta with the cursor: %v", sc)
	}

	sc, isErr, text = callTool(t, rg, "kg_neighbors", map[string]any{"object_id": w.rackID()})
	if isErr {
		t.Fatalf("kg_neighbors: %s", text)
	}
	meta, _ = sc["meta"].(map[string]any)
	if _, ok := sc["data"].([]any); !ok || meta["object"] == nil {
		t.Fatalf("kg_neighbors is data[] and the object is in meta: %v", sc)
	}

	// a refused request has the one error body, with the field it names in errors[] and a fix
	if _, isErr, text = callTool(t, rg, "kg_reachable", map[string]any{"object_id": w.rackID()}); !isErr || !strings.Contains(text, `"fix"`) || !strings.Contains(text, `"pointer":"/link_types"`) {
		t.Fatalf("kg_reachable without link types: %v %s", isErr, text)
	}

	if _, isErr, text = callTool(t, rg, "kg_get", map[string]any{"object_id": "ob_nothing"}); !isErr || errorCode(t, text) != "not_found.resource" {
		t.Fatalf("a missing object has the code of the REST route: %v %s", isErr, text)
	}
}
