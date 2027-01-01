package mcpapi

import (
	"slices"
	"testing"
)

// [REQ-1504]
// kg_find takes counts_by_type as REST does, false unless it is given, and the schema of its answer does not require the counts.
func TestFindTakesCountsByTypeAsRESTDoesAndDoesNotPromiseTheCounts(t *testing.T) {
	w := newReadWorld(t)
	rg := readRig(t, w)
	for _, args := range []map[string]any{{"object_type": "Rack"}, {"object_type": "Rack", "counts_by_type": true}} {
		if _, isErr, text := callTool(t, rg, "kg_find", args); isErr {
			t.Fatalf("kg_find %v: %s", args, text)
		}
	}
	if n := len(w.reads.finds); n != 2 || w.reads.finds[0].CountsByType || !w.reads.finds[1].CountsByType {
		t.Fatalf("the argument as the read got it: %+v", w.reads.finds)
	}
	var tool map[string]any
	for _, x := range rg.do(modernCall(t, tokViewer, "tools/list", nil)).result(t)["tools"].([]any) {
		if m := x.(map[string]any); m["name"] == "kg_find" {
			tool = m
		}
	}
	arg, _ := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)["counts_by_type"].(map[string]any)
	if arg["type"] != "boolean" {
		t.Errorf("the argument of the schema: %v", arg)
	}
	meta := tool["outputSchema"].(map[string]any)["properties"].(map[string]any)["meta"].(map[string]any)
	required, _ := meta["required"].([]any)
	if meta["properties"].(map[string]any)["counts_by_type"] == nil || len(required) == 0 || slices.Contains(required, any("counts_by_type")) {
		t.Errorf("counts_by_type is in the answer only when asked for: %v", meta["required"])
	}
}
