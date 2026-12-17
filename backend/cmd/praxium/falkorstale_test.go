package main

import (
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// ADR-0217: a graph that holds another set of properties than the one copied now is made again when the definitions the server holds change, with no run of a
// source, and it is not read until it is. Every helper this file adds starts with fst.

const fstOwner = `{"name":"org.rack_owner","value_type":"string","sensitivity":"%s"}`

func fstOrg(t *testing.T, sensitivity string) string {
	t.Helper()
	return rvtOrgFile(t, strings.Replace(fstOwner, "%s", sensitivity, 1))
}

// fstHolds says whether some node of the graph holds the value of the property of the ledger.
func fstHolds(f *falkorsink.Fake, graph string) bool {
	for _, n := range f.Nodes(graph) {
		for k := range n.Props {
			if strings.Contains(k, "rack_owner") {
				return true
			}
		}
	}
	return false
}

// [REQ-1182] [REQ-1180] [ADR-0217]
// A property whose sensitivity is raised above what the graph store holds (open) is merged and followed with no run of any source in between: the graph that holds the
// values of before is refused to a Cypher read (graph_rebuilding, with the time to ask again) from that moment, and is made again by the server at once, after which
// the property is not in it and the read goes through. The REST route and the tool of MCP are refused alike.
func TestFstARaisedSensitivityMakesTheGraphBeMadeAgainAndRefusesItsReadsMeanwhile(t *testing.T) {
	pgconn.TestInParallel(t)
	d := modelWiring(t)
	dsn := pgstore.NewTestDatabase(t)
	dir := t.TempDir() + "/data"
	rvtApply(t, d, dir, fstOrg(t, "open"))
	if code, out, errOut := rvtIngestInto(t, d, dsnFile(t, dsn), dir, e2eLedgerToOwner(t)); code != exitOK || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("the ingestion: %d %s%s", code, out, errOut)
	}
	f := falkorsink.NewFake(t, "", "")
	s := gsdServeWith(t, dsn, nil, "-store-data-dir", dir, "-definitions-poll", "0", "-falkordb-addr", f.Addr())
	var seen []string
	call := func(method, path, body, key string) (int, map[string]any) {
		return s.gsdCall(t, &seen, method, path, body, key)
	}
	gqdRebuild(t, s, call, "key-fst-0001")
	f.SetReader(func(string, string, map[string]any) (falkorsink.FakeResult, string) {
		return falkorsink.FakeResult{Columns: []string{"x"}, Rows: [][]any{{1}}}, ""
	})
	if !fstHolds(f, "praxium_main") {
		t.Fatalf("the graph holds the open property: %v", f.Nodes("praxium_main"))
	}
	if code, out := call("POST", "/v1/kgs/main/graph-store:query", `{"query":"RETURN 1"}`, ""); code != http.StatusOK {
		t.Fatalf("a read of a graph that holds what is copied: %d %v", code, out)
	}

	// the copy fails where it begins (the graph is not touched), so that what a read finds in the meantime can be looked at
	var mu sync.Mutex
	failing := true
	f.SetFault(func(args []string) string {
		mu.Lock()
		defer mu.Unlock()
		if failing && args[0] == "GRAPH.DELETE" {
			return "ERR the server is busy"
		}
		return ""
	})

	// the sensitivity goes above what the store holds, with no run of a source; the server follows it
	rvtApply(t, d, dir, fstOrg(t, "restricted"))
	if code, out := call("POST", "/v1/definitions:reload", ``, "key-fst-0002"); code != http.StatusOK {
		t.Fatalf("the reload: %d %v", code, out)
	}
	for i := 0; !fstDeleted(f); i++ {
		if i == 1500 {
			t.Fatalf("the server did not start to make the graph again: %s", s.errs())
		}
		time.Sleep(20 * time.Millisecond)
	}
	before := len(f.ROQueries())
	code, out := call("POST", "/v1/kgs/main/graph-store:query", `{"query":"MATCH (n) RETURN n LIMIT 5"}`, "")
	params, _ := out["params"].(map[string]any)
	if code != http.StatusConflict || out["code"] != "conflict.state_not_allowed" || params["reason"] != "graph_rebuilding" || params["retry_after_seconds"] == nil {
		t.Fatalf("a read of the graph that holds the old values: %d %v", code, out)
	}
	for _, q := range f.ROQueries()[before:] {
		if strings.Contains(q, "MATCH (n) RETURN n") {
			t.Errorf("the query was run on a graph that holds what the model no longer lets out: %q", q)
		}
	}
	// /mcp takes an account of the role viewer alone: a second server over the same database and folder, with its own lock key, reads for it
	viewer := gsdServeWith(t, s.dsn, func(d *wiring) { d.serverLock = pgconn.ServerLockOptions{Key: 0x7669657765720002} }, "-dev-roles", "viewer",
		"-store-data-dir", dir, "-definitions-poll", "0", "-falkordb-addr", f.Addr())
	res := viewer.mcpToolCall(t, "kg_cypher", map[string]any{"query": "MATCH (n) RETURN n LIMIT 5"})
	if res["isError"] != true || !strings.Contains(jsonText(res), "graph_rebuilding") {
		t.Errorf("the tool is refused alike: %v", res)
	}
	if _, one := call("GET", "/v1/kgs/main", ``, ""); gsdData(one)["graph_export"].(map[string]any)["stale"] != true {
		t.Errorf("the KG says its graph is stale: %v", one)
	}
	mu.Lock()
	failing = false
	mu.Unlock()
	gqdRebuild(t, s, call, "key-fst-0003")

	// the graph is made again with no run of a source, and the property is not in it
	for i := 0; ; i++ {
		_, one := call("GET", "/v1/kgs/main", ``, "")
		ex, _ := gsdData(one)["graph_export"].(map[string]any)
		if ex["ok"] == true && ex["running"] == false && ex["stale"] == false && ex["whole"] == true && fstReloaded(f) {
			break
		}
		if i == 500 {
			t.Fatalf("the graph was not made again: %v %s", one, s.errs())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if fstHolds(f, "praxium_main") {
		t.Errorf("the property is still in the graph: %v", f.Nodes("praxium_main"))
	}
	if code, out := call("POST", "/v1/kgs/main/graph-store:query", `{"query":"RETURN 1"}`, ""); code != http.StatusOK {
		t.Errorf("a read of the graph that was made again: %d %v", code, out)
	}
}

// fstDeleted says the server tried to delete the graph to make it again.
func fstDeleted(f *falkorsink.Fake) bool {
	for _, l := range f.Log() {
		if strings.HasPrefix(l, "GRAPH.DELETE") {
			return true
		}
	}
	return false
}

// fstReloaded says the graph of main has its meta node again (the load is over).
func fstReloaded(f *falkorsink.Fake) bool { return f.Meta("praxium_main") != nil }
