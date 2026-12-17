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

// [REQ-1861] [REQ-1868] The rest of the tools follow the rules of REST too: a list is data[] with what rides beside it in meta (the summary of health, the
// columns of the rows), a single thing is the data itself, and the rows of a query carry the point of the KG and whether they are whole as every read does.
func TestRcsMCPObserveDuplicateAndQueryToolsAnswerAsRESTDoes(t *testing.T) {
	w := newReadWorld(t)
	w.withObserve(t)
	first, _ := w.withDuplicates(t)
	desk := &cyphDesk{ans: cyphAnswer(2)}
	fq := &fakeQueries{tools: []QueryTool{rackQuery()}, ans: QueryAnswer{Columns: []QueryColumn{{Name: "name", Type: "text"}, {Name: "cores", Type: "int4"}},
		Rows: [][]any{{"srv-1", 64.0}}, Generation: 2, ChangeSeq: 9}}
	rg := readRig(t, w, func(c *Config) { c.Cypher, c.Queries = desk, fq })

	lists := map[string]map[string]any{
		"kg_health":         {"kg": "main-kg"},
		"kg_duplicates":     {"kg": "main-kg"},
		"kg_cypher":         {"query": "MATCH (n) RETURN n.praxium_name"},
		"q_servers_in_rack": {"rack_name": "rack-a-01"},
	}
	for name, args := range lists {
		sc, isErr, text := callTool(t, rg, name, args)
		if isErr {
			t.Fatalf("%s: %s", name, text)
		}
		meta, _ := sc["meta"].(map[string]any)
		rows, isList := sc["data"].([]any)
		if !isList || len(rows) == 0 || meta["returned"] != float64(len(rows)) || meta["result_complete"] != true || meta["truncated"] != false || meta["values_truncated"] != false {
			t.Errorf("%s: a list is data[] and the rest is in meta: %v", name, sc)
		}
	}
	// what rides beside the rows is in meta, as REST has it
	sc, _, _ := callTool(t, rg, "kg_health", lists["kg_health"])
	if sum, _ := sc["meta"].(map[string]any)["summary"].(map[string]any); sum["total"] == nil {
		t.Errorf("the summary of health is in meta: %v", sc["meta"])
	}
	sc, _, _ = callTool(t, rg, "q_servers_in_rack", lists["q_servers_in_rack"])
	if m := sc["meta"].(map[string]any); m["generation"] != 2.0 || m["change_seq"] != 9.0 || len(m["columns"].([]any)) != 2 || m["kg"] != "main" {
		t.Errorf("a saved query gives the point it was read at and its columns in meta: %v", m)
	}
	// one thing is the data itself
	sc, _, _ = callTool(t, rg, "kg_duplicates", map[string]any{"kg": "main-kg", "candidate_id": first})
	if one, ok := sc["data"].(map[string]any); !ok || one["candidate_id"] != first {
		t.Errorf("one candidate is the data: %v", sc["data"])
	}
	sc, _, _ = callTool(t, rg, "kg_health", map[string]any{"kg": "main-kg", "resource_kind": "source", "resource_id": "src_servers"})
	if one, ok := sc["data"].(map[string]any); !ok || one["resource_id"] != "src_servers" {
		t.Errorf("one resource is the data: %v", sc["data"])
	}
}
