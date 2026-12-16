package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// mcpToolCall calls a tool of /mcp on a server of gsdServe as the dev token and gives the result member of the answer.
func (s *gsdServer) mcpToolCall(t *testing.T, tool string, args map[string]any) map[string]any {
	t.Helper()
	params := map[string]any{"name": tool, "arguments": args, "_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28", "io.modelcontextprotocol/clientCapabilities": map[string]any{}}}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": params})
	req, err := http.NewRequest(http.MethodPost, s.base+"/mcp", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("MCP-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "tools/call")
	req.Header.Set("Mcp-Name", tool)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	var msg map[string]any
	if err := json.Unmarshal(raw, &msg); err != nil || res.StatusCode != 200 {
		t.Fatalf("%s: %d %s", tool, res.StatusCode, raw)
	}
	out, _ := msg["result"].(map[string]any)
	return out
}

// [REQ-500] [REQ-512] [REQ-596] A server with -queries serves the tools of the interface over the same use case and the same executor the REST routes use: the list is the
// tools of the contract, the schema is described, the tools of reading say a KG that is not there as the REST routes do, and the reachable set goes to the desk of the queries.
func TestMCPToolsAreWiredToTheReadsAndTheQueries(t *testing.T) {
	s := gsdServe(t, pgstore.NewTestDatabase(t), "-dev-roles", "viewer", "-queries", "-queries-harden")
	listed := s.mcpListTools(t)
	if got := strings.Join(listed, ","); got != "kg_cypher,kg_duplicates,kg_find,kg_get,kg_health,kg_neighbors,kg_quality,kg_reachable,kg_schema,kg_whoami" {
		t.Fatalf("tools: %s", got)
	}
	res := s.mcpToolCall(t, "kg_schema", map[string]any{"name": "Rack", "detail": "full"})
	if res["isError"] == true || !strings.Contains(jsonText(res), `"object_types"`) {
		t.Fatalf("kg_schema: %v", res)
	}
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"kg_find", map[string]any{"object_type": "Rack"}},
		{"kg_reachable", map[string]any{"object_id": "ob_x", "link_types": []string{"runs_on"}}},
	} {
		res = s.mcpToolCall(t, tc.tool, tc.args)
		if res["isError"] != true || !strings.Contains(jsonText(res), "not_found.resource") {
			t.Errorf("%s on a KG that is not there: %v", tc.tool, res)
		}
	}
	res = s.mcpToolCall(t, "kg_reachable", map[string]any{"object_id": "ob_x", "link_types": []string{"Not A Name"}})
	if res["isError"] != true || !strings.Contains(jsonText(res), "invalid_input.field") {
		t.Errorf("a link type that is no name: %v", res)
	}
	if res = s.mcpToolCall(t, "kg_whoami", nil); !strings.Contains(jsonText(res), `"enforced":true`) {
		t.Errorf("the limits are on by default: %v", res)
	}
}

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func (s *gsdServer) mcpListTools(t *testing.T) []string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.base+"/mcp", strings.NewReader(listBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	for k, v := range listHeaders {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	var msg struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil || res.StatusCode != 200 {
		t.Fatalf("tools/list: %d %s", res.StatusCode, raw)
	}
	var names []string
	for _, tool := range msg.Result.Tools {
		names = append(names, tool.Name)
	}
	return names
}
