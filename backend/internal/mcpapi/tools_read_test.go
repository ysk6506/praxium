package mcpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// readWorld is a use case of the KG over a scratch store with a KG named main-kg: 2 sites with 2 racks each and 3 servers in a rack.
type readWorld struct {
	svc *kgread.Service
	fx  *graph.Fixture
}

func newReadWorld(t *testing.T) *readWorld {
	t.Helper()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(5))
	store := graph.NewScratchStore()
	kg, err := graph.NewTestKG(ctx, store, fx.Reg, ids, clock, graph.KGSpec{Name: "main-kg", Role: graph.RoleProduction})
	if err != nil {
		t.Fatal(err)
	}
	applier, err := graph.NewApplier(store, fx.Reg, graph.NewTestKeyProvider("h"), clock, ids, graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := applier.Acquire(ctx, kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applier.Apply(ctx, kg.ID, lease, fx.World(2, 2, 3)); err != nil {
		t.Fatal(err)
	}
	engine, err := query.New(store, fx.Reg, clock)
	if err != nil {
		t.Fatal(err)
	}
	return &readWorld{fx: fx, svc: &kgread.Service{Registry: fx.Reg, Queries: engine, KGs: store, Log: slog.New(slog.DiscardHandler)}}
}

func (w *readWorld) rackID() string { return w.fx.RackID(w.fx.SiteID("S00"), "R00").String() }

// callTool calls a tool as the viewer and returns the reply with its parts: the structured value, whether it is an error, and the text.
func callTool(t *testing.T, rg *rig, name string, args map[string]any) (structured map[string]any, isError bool, text string) {
	t.Helper()
	r := rg.do(modernCall(t, tokService, "tools/call", map[string]any{"name": name, "arguments": args}))
	if r.status != 200 {
		t.Fatalf("%s: %d %s", name, r.status, r.body)
	}
	res := r.result(t)
	isError, _ = res["isError"].(bool)
	structured, _ = res["structuredContent"].(map[string]any)
	for _, block := range res["content"].([]any) {
		text += block.(map[string]any)["text"].(string) + "\n"
	}
	return structured, isError, text
}

func errorCode(t *testing.T, text string) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &body); err != nil {
		t.Fatalf("not an error text: %q", text)
	}
	return body.Error.Code
}

func readRig(t *testing.T, w *readWorld, opts ...rigOption) *rig {
	return newRig(t, append([]rigOption{func(c *Config) { c.Reads = w.svc }}, opts...)...)
}

// [REQ-500] [REQ-589] kg_find asks the same use case the REST route asks, and answers meta, next, data, in that order, with the objects in data.
func TestFindAnswersMetaNextData(t *testing.T) {
	w := newReadWorld(t)
	rg := readRig(t, w)
	sc, isErr, text := callTool(t, rg, "kg_find", map[string]any{"object_type": "Rack", "limit": 2})
	if isErr {
		t.Fatalf("an error: %s", text)
	}
	if i, j, k := strings.Index(text, `"meta"`), strings.Index(text, `"next"`), strings.Index(text, `"data"`); !(0 < i && i < j && j < k) {
		t.Errorf("the order of meta, next, data in the text: %d %d %d\n%s", i, j, k, text)
	}
	meta, _ := sc["meta"].(map[string]any)
	data, _ := sc["data"].(map[string]any)
	items, _ := data["items"].([]any)
	if len(items) != 2 || meta["returned"] != float64(2) || meta["truncated"] != true || meta["next_cursor"] == nil || meta["result_complete"] != false {
		t.Fatalf("meta %v data %v", meta, data)
	}
	if meta["kg"] == nil || meta["hidden"] != false || meta["values_truncated"] != false || !strings.Contains(sc["next"].(string), "meta.next_cursor") {
		t.Errorf("meta %v next %v", meta, sc["next"])
	}
	// the next page by the cursor gives the other racks and ends the result
	sc2, _, _ := callTool(t, rg, "kg_find", map[string]any{"object_type": "Rack", "limit": 2, "cursor": meta["next_cursor"]})
	meta2 := sc2["meta"].(map[string]any)
	if meta2["returned"] != float64(2) || meta2["result_complete"] != true || sc2["next"] != nextWhole {
		t.Errorf("the second page: %v %v", meta2, sc2["next"])
	}
	// the read record names the tool, the type and the count, and no value
	lines := rg.log.find("mcp_read")
	last := lines[len(lines)-1]
	if last["tool"] != "kg_find" || last["result_count"] != float64(2) || last["kg"] != "main" {
		t.Errorf("read record %v", last)
	}
}

// [REQ-507] A page that is bigger than the limit of the size is asked for again with fewer items, and the cursor of it goes on from the last item
// it holds: the pages together hold every object once.
func TestFindMakesThePageSmallerByAskingAgain(t *testing.T) {
	w := newReadWorld(t)
	rg := readRig(t, w, func(c *Config) { c.MaxResultBytes = 700 })
	seen := map[string]bool{}
	args := map[string]any{"object_type": "PhysicalServer", "limit": 12}
	pages, smaller := 0, false
	for {
		sc, isErr, text := callTool(t, rg, "kg_find", args)
		if isErr {
			t.Fatalf("an error: %s", text)
		}
		meta, data := sc["meta"].(map[string]any), sc["data"].(map[string]any)
		for _, it := range data["items"].([]any) {
			id := it.(map[string]any)["object_id"].(string)
			if seen[id] {
				t.Fatalf("%s is in two pages", id)
			}
			seen[id] = true
		}
		smaller = smaller || strings.Contains(sc["next"].(string), "made smaller")
		if pages++; pages > 30 {
			t.Fatal("the pages do not end")
		}
		if meta["next_cursor"] == nil {
			break
		}
		args["cursor"] = meta["next_cursor"]
	}
	if len(seen) != 12 || !smaller || pages < 2 {
		t.Errorf("objects %d, smaller %v, pages %d", len(seen), smaller, pages)
	}
}

// [REQ-149] [REQ-500] [REQ-512] kg_get and kg_neighbors read one object and its links; the arguments the tool does not offer are refused by name, and a missing object
// id is the field that is missing, as the REST route says it.
func TestGetAndNeighbors(t *testing.T) {
	w := newReadWorld(t)
	rg := readRig(t, w)
	sc, isErr, text := callTool(t, rg, "kg_get", map[string]any{"object_id": w.rackID()})
	if isErr {
		t.Fatalf("get: %s", text)
	}
	data := sc["data"].(map[string]any)
	if data["object"].(map[string]any)["object_id"] != w.rackID() || data["identifiers"] != nil || data["link_counts"] != nil {
		t.Errorf("a brief get gives the attributes only: %v", data)
	}
	sc, _, _ = callTool(t, rg, "kg_get", map[string]any{"object_id": w.rackID(), "detail": "full"})
	if data = sc["data"].(map[string]any); data["link_counts"] == nil {
		t.Errorf("a full get adds the link counts: %v", data)
	}
	if sc, isErr, _ = callTool(t, rg, "kg_neighbors", map[string]any{"object_id": w.rackID()}); isErr || len(sc["data"].(map[string]any)["items"].([]any)) == 0 {
		t.Errorf("neighbors: %v", sc)
	}
	for name, c := range map[string]struct {
		args map[string]any
		code string
	}{
		"no object":      {map[string]any{}, "invalid_input.field_required"},
		"an unknown arg": {map[string]any{"object_id": w.rackID(), "min_seq": 3}, "invalid_input.field"},
		"evidence":       {map[string]any{"object_id": w.rackID(), "include": []string{"evidence"}}, "invalid_input.include_unknown"},
		"no such object": {map[string]any{"object_id": "ob_nothing"}, "not_found.resource"},
		"a wrong detail": {map[string]any{"object_id": w.rackID(), "detail": "huge"}, "invalid_input.field"},
		"no such kg":     {map[string]any{"object_id": w.rackID(), "kg": "elsewhere"}, "not_found.resource"},
	} {
		tool := "kg_get"
		if name == "no object" {
			tool = "kg_neighbors"
		}
		sc, isErr, text := callTool(t, rg, tool, c.args)
		if !isErr || sc != nil || errorCode(t, text) != c.code {
			t.Errorf("%s: error %v, structured %v, text %s", name, isErr, sc, text)
		}
		if name == "no such object" { // the code is the one the use case gives the REST route
			if _, p := w.svc.AskGet(context.Background(), kgread.Request{Subject: access.Subject{ID: "x"}, KG: "main"}, strings.NewReader(`{"object_id":"ob_nothing"}`)); p == nil || p.Code != c.code {
				t.Errorf("the use case says %+v", p)
			}
		}
	}
}

// [REQ-509] What is not there is said in fixed ways: a value that is not known is empty with the grade unknown, an attribute the type has not is not
// in the list, what is hidden is a mark of meta. (A stale value and a masked one have their own marks in the attribute, which the use case gives.)
func TestMissingValuesHaveFixedForms(t *testing.T) {
	w := newReadWorld(t)
	rg := readRig(t, w)
	id := w.fx.ServerID("SN-000102").String()
	sc, isErr, text := callTool(t, rg, "kg_get", map[string]any{"object_id": id})
	if isErr {
		t.Fatalf("%s", text)
	}
	names := map[string]bool{}
	for _, a := range sc["data"].(map[string]any)["attributes"].([]any) {
		names[a.(map[string]any)["name"].(string)] = true
	}
	if names["rack_units"] || len(names) == 0 {
		t.Errorf("attributes of a server: %v", names)
	}
	if meta := sc["meta"].(map[string]any); meta["hidden"] != false {
		t.Errorf("hidden: %v", meta)
	}
	for _, a := range sc["data"].(map[string]any)["attributes"].([]any) {
		m := a.(map[string]any)
		if _, has := m["value"]; !has || m["stale"] == nil {
			t.Errorf("an attribute has its value place and its stale mark: %v", m)
		}
	}
}

// [REQ-510] The text of the KG is made safe: control characters and the controls of direction are taken out of the values, a long value is cut and meta says so.
func TestValuesAreCleanedAndCutIsMarked(t *testing.T) {
	data := map[string]any{"items": []any{map[string]any{"display_name": "rack‮-1\u0007", "note": strings.Repeat("a", 900)}}}
	out, cut, err := safeData(data)
	if err != nil || !cut {
		t.Fatalf("cut %v err %v", cut, err)
	}
	item := out.(map[string]any)["items"].([]any)[0].(map[string]any)
	if item["display_name"] != "rack-1" || len([]rune(item["note"].(string))) != maxValueRunes {
		t.Errorf("item %v", item)
	}
	_, meta, _, _ := answerOfForTest(data)
	if meta.ValuesTruncated != true {
		t.Errorf("meta %+v", meta)
	}
}

func answerOfForTest(data any) (envelope, readMeta, int, error) {
	env, count, _, err := answerOf(map[string]any{}, data, "x", nil)
	m, _ := env.Meta.(readMeta)
	return env, m, count, err
}

// [REQ-596] kg_schema lists the names of the model, finds them by a word, and reads one type in full with its properties and the rules of its links.
func TestSchemaListsSearchesAndReadsOne(t *testing.T) {
	w := newReadWorld(t)
	rg := readRig(t, w)
	sc, isErr, text := callTool(t, rg, "kg_schema", nil)
	if isErr {
		t.Fatalf("%s", text)
	}
	data := sc["data"].(map[string]any)
	types := data["object_types"].([]any)
	if len(types) < 5 || data["detail"] != nil || types[0].(map[string]any)["description"] != nil {
		t.Fatalf("a brief list has names only: %v", data["object_types"])
	}
	sc, _, _ = callTool(t, rg, "kg_schema", map[string]any{"name": "Rack", "detail": "full"})
	data = sc["data"].(map[string]any)
	detail, _ := data["detail"].(map[string]any)
	if detail == nil || detail["kind"] != "object_type" || detail["name"] != "Rack" || len(detail["properties"].([]any)) == 0 || len(detail["link_rules"].([]any)) == 0 {
		t.Fatalf("detail %v", detail)
	}
	rule := detail["link_rules"].([]any)[0].(map[string]any)
	if !strings.Contains(rule["example"].(string), ".src") || !strings.Contains(rule["example"].(string), ".dst") {
		t.Errorf("a rule shows the join: %v", rule)
	}
	if got := len(data["object_types"].([]any)); got == 0 || got > 5 {
		t.Errorf("a word finds few names: %d", got)
	}
	// a list that is too long for the size drops its descriptions
	small := readRig(t, w, func(c *Config) { c.MaxResultBytes = 600 })
	sc, _, _ = callTool(t, small, "kg_schema", map[string]any{"detail": "full"})
	if sc["meta"].(map[string]any)["truncated"] != true || sc["next"] != schemaNextCut {
		t.Errorf("meta %v next %v", sc["meta"], sc["next"])
	}
	_ = model.SensitivityOpen
}

// A server that has no store says so at the call.
func TestReadToolsWithoutAStoreAreUnavailable(t *testing.T) {
	rg := newRig(t)
	for _, tool := range []string{"kg_find", "kg_get", "kg_neighbors", "kg_schema", "kg_reachable"} {
		args := map[string]any{"object_id": "x", "link_types": []string{"runs_on"}}
		for k := range args {
			if (tool == "kg_find" || tool == "kg_schema") || (tool != "kg_reachable" && k == "link_types") {
				delete(args, k)
			}
		}
		_, isErr, text := callTool(t, rg, tool, args)
		if !isErr || errorCode(t, text) != "server.unavailable" {
			t.Errorf("%s: %v %s", tool, isErr, text)
		}
	}
}
