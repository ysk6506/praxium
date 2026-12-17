package mcpapi

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// kg_health and kg_quality (ADR-0232) ask the use cases the REST questions ask. The names in the tests are made up.

var obsNow = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

// withObserve gives the world an observability over a memory store: the health of two sources (one of which fails), and the fill of Rack.name at two versions
// and of PhysicalServer.name at one.
func (w *readWorld) withObserve(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	kgs, err := w.svc.KGs.ListKGs(ctx)
	if err != nil || len(kgs) == 0 {
		t.Fatalf("%v %d", err, len(kgs))
	}
	id := kgs[0].ID.String()
	st := observe.NewMem()
	w.svc.Observe = observe.New(observe.Config{Store: st, Defs: observe.SampleDefinitions(), KGs: w.svc.KGs, Registry: func() *model.Registry { return w.svc.Registry }, Clock: kernel.NewManualClock(obsNow)})
	bad := observe.CauseRef{Kind: observe.ResSource, ID: "src_servers", Check: "run_failed", State: observe.Failing}
	row := func(kind, rid, state, own string, causes ...observe.CauseRef) observe.Health {
		return observe.Health{KG: id, Kind: kind, ID: rid, State: state, Own: own, Causes: causes, Since: obsNow.Add(-time.Hour), Evaluated: obsNow, Set: 1}
	}
	rows := []observe.Health{
		row(observe.ResSource, "src_racks", observe.Healthy, observe.Healthy),
		row(observe.ResSource, "src_servers", observe.Failing, observe.Failing, bad),
		row(observe.ResDataset, "src_servers/ds_servers", observe.AffectedUpstream, observe.Healthy, bad),
		row(observe.ResFeed, "f_servers", observe.AffectedUpstream, observe.Healthy, bad),
		row(observe.ResObjectType, "Rack", observe.Healthy, observe.Healthy),
		row(observe.ResObjectType, "PhysicalServer", observe.AffectedUpstream, observe.Healthy, bad),
	}
	if _, err := st.ReplaceHealth(ctx, id, rows, obsNow); err != nil {
		t.Fatal(err)
	}
	fill := func(res string, seq, num, den int64) observe.Signal {
		return observe.Signal{KG: id, Kind: observe.ResAttribute, ID: res, Metric: observe.MAttributeFill, Window: observe.WindowVersion,
			At: obsNow.Add(time.Duration(seq) * time.Minute), Value: float64(num) / float64(den), Num: num, Den: den, Seq: seq}
	}
	if err := st.AppendSignals(ctx, []observe.Signal{fill("Rack.name", 1, 8, 10), fill("Rack.name", 2, 9, 10), fill("PhysicalServer.name", 2, 5, 10)}); err != nil {
		t.Fatal(err)
	}
}

// grantBook is the grants of a caller, by the id of its account.
type grantBook []access.Grant

func (b grantBook) GrantsOf(_ context.Context, id string) ([]access.Grant, error) {
	var out []access.Grant
	for _, g := range b {
		if g.SubjectID == id {
			out = append(out, g)
		}
	}
	return out, nil
}

// asAgent gives the use case a grant for the service account of the rig (agent-1): the scope it reads, at open.
func (w *readWorld) asAgent(scope access.Scope) {
	w.svc.Now = func() time.Time { return obsNow }
	w.svc.Grants = grantBook{{ID: "g-1", SubjectID: "agent-1", SubjectKind: access.SubjectSystemAccount, Role: access.RoleViewer, Scope: scope, MaxGrade: access.GradeOpen,
		GrantedBy: "root", GrantedAt: obsNow.Add(-time.Hour)}}
}

// withScopeKey makes attribute 35 of the types a scope key, so that a grant may cut the rows by a condition on it (ADR-0204).
func (w *readWorld) withScopeKey(t *testing.T) {
	t.Helper()
	defs := w.svc.Registry.Definitions().Clone()
	mark := func(props []model.Property) {
		for j := range props {
			props[j].ScopeKey = props[j].AttrNo == 35
		}
	}
	for i := range defs.ObjectTypes {
		mark(defs.ObjectTypes[i].Properties)
	}
	for i := range defs.Traits {
		mark(defs.Traits[i].Properties)
	}
	reg, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	w.svc.Registry = reg
}

// dataItems is the rows of a list: the data of the answer (ADR-0253), as REST gives them.
func dataItems(t *testing.T, sc map[string]any) []any {
	t.Helper()
	items, ok := sc["data"].([]any)
	if !ok {
		t.Fatalf("the data is not a list: %v", sc["data"])
	}
	return items
}

// [REQ-1340] kg_health answers the question health of the use case in meta, next, data: the summary and the resources, one resource with what is downstream of it,
// and a caller that asks for a state or a kind gets those only.
func TestKGHealthAnswersTheQuestionHealth(t *testing.T) {
	w := newReadWorld(t)
	w.withObserve(t)
	rg := readRig(t, w)
	sc, isErr, text := callTool(t, rg, "kg_health", map[string]any{"kg": "main-kg"})
	if isErr {
		t.Fatalf("an error: %s", text)
	}
	if i, j, k := strings.Index(text, `"meta"`), strings.Index(text, `"next"`), strings.Index(text, `"data"`); !(0 < i && i < j && j < k) {
		t.Errorf("the order of meta, next, data: %d %d %d", i, j, k)
	}
	meta := sc["meta"].(map[string]any)
	// the summary by state rides in meta beside the rows, as REST gives it
	sum := meta["summary"].(map[string]any)
	if len(dataItems(t, sc)) != 6 || meta["returned"] != float64(6) || meta["result_complete"] != true || meta["some_hidden"] != false || sum["total"] != float64(6) {
		t.Fatalf("meta %v summary %v", meta, sum)
	}
	// the same answer the use case gives
	want, p := w.svc.AskHealth(context.Background(), kgread.Request{Subject: access.Subject{ID: "agent-1"}, KG: "main-kg", Agent: true}, strings.NewReader(`{}`))
	if p != nil || len(want.Data.(map[string]any)["items"].([]map[string]any)) != 6 {
		t.Fatalf("the use case: %+v %+v", p, want)
	}
	sc, _, _ = callTool(t, rg, "kg_health", map[string]any{"kg": "main-kg", "states": []string{"failing"}, "resource_kinds": []string{"source"}})
	if items := dataItems(t, sc); len(items) != 1 || items[0].(map[string]any)["resource_id"] != "src_servers" {
		t.Errorf("the failing source: %v", sc)
	}
	sc, _, _ = callTool(t, rg, "kg_health", map[string]any{"kg": "main-kg", "limit": 2})
	if meta = sc["meta"].(map[string]any); meta["truncated"] != true || meta["result_complete"] != false || meta["returned"] != float64(2) || !strings.Contains(sc["next"].(string), "limit") {
		t.Errorf("cut at the limit: %v %v", meta, sc["next"])
	}
	// one resource: what is downstream comes with detail full
	sc, _, _ = callTool(t, rg, "kg_health", map[string]any{"kg": "main-kg", "resource_kind": "source", "resource_id": "src_servers", "detail": "full"})
	// one resource is the data itself, as REST gives it for GET .../health/{kind}/{id}
	res := sc["data"].(map[string]any)
	if res["health_state"] != "failing" || res["downstream"].(map[string]any)["count"] != float64(3) || sc["meta"].(map[string]any)["returned"] != float64(1) {
		t.Errorf("one resource: %v", sc)
	}
	sc, _, _ = callTool(t, rg, "kg_health", map[string]any{"kg": "main-kg", "resource_kind": "source", "resource_id": "src_servers"})
	if _, has := sc["data"].(map[string]any)["downstream"]; has {
		t.Errorf("downstream is not asked for: %v", sc)
	}
	for name, args := range map[string]map[string]any{
		"unknown":    {"colour": "red"},
		"half pair":  {"resource_kind": "source"},
		"bad state":  {"states": []string{"purple"}},
		"big limit":  {"limit": 501},
		"bad detail": {"detail": "huge"},
	} {
		args["kg"] = "main-kg"
		if _, isErr, text := callTool(t, rg, "kg_health", args); !isErr || !strings.HasPrefix(errorCode(t, text), "invalid_input") {
			t.Errorf("%s: %v %s", name, isErr, text)
		}
	}
}

// [REQ-1340] kg_quality answers the question quality: the series of the numbers kept at each version, the comparison of the newest two points, and the points
// cut to a limit.
func TestKGQualityAnswersTheQuestionQuality(t *testing.T) {
	w := newReadWorld(t)
	w.withObserve(t)
	rg := readRig(t, w)
	sc, isErr, text := callTool(t, rg, "kg_quality", map[string]any{"kg": "main-kg", "metrics": []string{"attribute_fill"}, "resource_kind": "attribute", "resource_id": "Rack.name", "compare": true})
	if isErr {
		t.Fatalf("an error: %s", text)
	}
	series := sc["data"].(map[string]any)["series"].([]any)
	if len(series) != 1 {
		t.Fatalf("series: %v", sc)
	}
	one := series[0].(map[string]any)
	if one["resource_id"] != "Rack.name" || len(one["points"].([]any)) != 2 || one["compare"].(map[string]any)["delta"].(float64) < 0.0999 {
		t.Errorf("the comparison of the two versions: %v", one)
	}
	meta := sc["meta"].(map[string]any)
	if meta["some_hidden"] != false || meta["result_complete"] != true || meta["returned"] != float64(4) || sc["next"] != qualityNextWhole {
		t.Errorf("meta %v next %v", meta, sc["next"])
	}
	sc, _, _ = callTool(t, rg, "kg_quality", map[string]any{"kg": "main-kg", "metrics": []string{"attribute_fill"}, "limit": 1})
	for _, s := range sc["data"].(map[string]any)["series"].([]any) {
		if pts := s.(map[string]any)["points"].([]any); len(pts) != 1 {
			t.Errorf("the newest point only: %v", pts)
		}
	}
	for name, args := range map[string]map[string]any{
		"half pair": {"resource_id": "Rack.name"},
		"bad time":  {"since": "yesterday"},
		"unknown":   {"colour": "red"},
		"no metric": {"metrics": []string{"no_such_metric"}},
	} {
		args["kg"] = "main-kg"
		if _, isErr, _ := callTool(t, rg, "kg_quality", args); !isErr {
			t.Errorf("%s is refused", name)
		}
	}
}

// [REQ-1340] A server that does not judge the health answers server.unavailable, and a tool whose answer is too long is made smaller by a limit it halves.
func TestObserveToolsWithoutObservabilityAndWithALongAnswer(t *testing.T) {
	w := newReadWorld(t)
	rg := readRig(t, w)
	for _, tool := range []string{"kg_health", "kg_quality"} {
		if _, isErr, text := callTool(t, rg, tool, map[string]any{"kg": "main-kg"}); !isErr || errorCode(t, text) != "server.unavailable" {
			t.Errorf("%s without observability: %v %s", tool, isErr, text)
		}
	}
	w.withObserve(t)
	small := readRig(t, w, func(c *Config) { c.MaxResultBytes = 1500 })
	sc, isErr, text := callTool(t, small, "kg_health", map[string]any{"kg": "main-kg"})
	if isErr {
		t.Fatalf("an error: %s", text)
	}
	meta := sc["meta"].(map[string]any)
	if n := len(dataItems(t, sc)); n < 1 || n >= 6 || meta["truncated"] != true || meta["result_complete"] != false {
		t.Errorf("the page was made smaller: %d %v", n, meta)
	}
}

// [REQ-1341] The scope of what kg_health and kg_quality give is the scope of the reads of the KG, judged in the one place that REST asks (ObserveScope): a caller that
// reads Rack only sees the health of what Rack is made of and is told that something is hidden but not how many, a resource it does not see is not found, and a caller
// whose rows of a type are cut by a condition is refused a ratio of that type as REST refuses it (row_scope_aggregate).
func TestObserveToolsAreCutByTheScopeOfTheCaller(t *testing.T) {
	w := newReadWorld(t)
	w.withObserve(t)
	w.asAgent(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}})
	rg := readRig(t, w)
	sc, isErr, text := callTool(t, rg, "kg_health", map[string]any{"kg": "main-kg"})
	if isErr {
		t.Fatalf("an error: %s", text)
	}
	seen := map[string]bool{}
	for _, it := range dataItems(t, sc) {
		m := it.(map[string]any)
		seen[m["resource_kind"].(string)+" "+m["resource_id"].(string)] = true
	}
	if !seen["object_type Rack"] || !seen["source src_racks"] || seen["object_type PhysicalServer"] || seen["source src_servers"] || seen["feed f_servers"] {
		t.Errorf("what a caller of Rack sees: %v", seen)
	}
	if meta := sc["meta"].(map[string]any); meta["some_hidden"] != true || meta["hidden_count"] != nil {
		t.Errorf("hidden is told without a number: %v", meta)
	}
	if _, isErr, text := callTool(t, rg, "kg_health", map[string]any{"kg": "main-kg", "resource_kind": "object_type", "resource_id": "PhysicalServer"}); !isErr || errorCode(t, text) != "not_found.resource" {
		t.Errorf("a resource that is hidden: %v %s", isErr, text)
	}
	sc, _, _ = callTool(t, rg, "kg_quality", map[string]any{"kg": "main-kg", "metrics": []string{"attribute_fill"}})
	for _, s := range sc["data"].(map[string]any)["series"].([]any) {
		if s.(map[string]any)["resource_id"] == "PhysicalServer.name" {
			t.Errorf("the fill of a type that is not read: %v", s)
		}
	}
	if sc["meta"].(map[string]any)["some_hidden"] != true {
		t.Errorf("quality says something is hidden: %v", sc["meta"])
	}

	// a caller whose rows of a type are cut by a condition on a scope key
	cut := readWorld{svc: w.svc, fx: w.fx, reads: w.reads}
	cut.withScopeKey(t)
	cut.asAgent(access.Scope{Conditions: map[string][]string{"domain_scope_label": {"alpha"}}})
	cutRig := readRig(t, &cut)
	_, isErr, text = callTool(t, cutRig, "kg_quality", map[string]any{"kg": "main-kg", "metrics": []string{"attribute_fill"}, "resource_kind": "attribute", "resource_id": "Rack.name"})
	if !isErr || errorCode(t, text) != "permission.not_in_scope" || !strings.Contains(text, "row_scope_aggregate") {
		t.Errorf("a ratio over cut rows: %v %s", isErr, text)
	}
	sc, isErr, text = callTool(t, cutRig, "kg_quality", map[string]any{"kg": "main-kg", "metrics": []string{"attribute_fill"}})
	if isErr || len(sc["data"].(map[string]any)["series"].([]any)) != 0 || sc["meta"].(map[string]any)["some_hidden"] != true {
		t.Errorf("a list leaves the ratios of cut rows out: %v %s", isErr, text)
	}
}

// [REQ-1342] A call of kg_health or kg_quality is counted in the objects the account may read in an hour, as every tool is (the items it gave), is refused when the
// account has spent them, and leaves a line of the read record (mcp_read) with the tool, the KG and the count and no value.
func TestObserveToolsAreLimitedAndAudited(t *testing.T) {
	w := newReadWorld(t)
	w.withObserve(t)
	audit := access.NewMemoryAuditLog(0, nil)
	clock := kernel.NewManualClock(obsNow)
	limits := kgread.NewAccountLimits(kgread.LimitSettings{ObjectsPerHour: 8}, clock)
	rg := readRig(t, w, func(c *Config) { c.Audit, c.Limits = audit, limits })
	if _, isErr, text := callTool(t, rg, "kg_health", map[string]any{"kg": "main-kg"}); isErr {
		t.Fatalf("the first call: %s", text)
	}
	// 6 resources were read; the quality gives 2 measured versions and 3 points: the account is over its 8
	if _, isErr, text := callTool(t, rg, "kg_quality", map[string]any{"kg": "main-kg", "metrics": []string{"attribute_fill"}}); isErr {
		t.Fatalf("the second call: %s", text)
	}
	if _, isErr, text := callTool(t, rg, "kg_health", map[string]any{"kg": "main-kg"}); !isErr || errorCode(t, text) != "rate_limited.compute_budget" {
		t.Errorf("over the hour: %v %s", isErr, text)
	}
	clock.Advance(time.Hour + time.Second)
	if _, isErr, text := callTool(t, rg, "kg_health", map[string]any{"kg": "main-kg"}); isErr {
		t.Errorf("after an hour: %s", text)
	}
	lines, err := audit.Query(context.Background(), access.AuditQuery{Action: access.ActionMCPRead})
	if err != nil || len(lines) != 4 {
		t.Fatalf("four calls, four lines: %d %v", len(lines), err)
	}
	// the newest line is first
	first := lines[3]
	if first.TargetKind != "tool" || first.TargetID != "kg_health" || first.Outcome != access.OutcomeOK || first.Detail["result_count"] != 6 || first.KG != "main-kg" {
		t.Errorf("the line of a read: %+v", first)
	}
	if lines[2].TargetID != "kg_quality" || lines[2].Detail["result_count"] != 5 || lines[1].Outcome != access.OutcomeRefused {
		t.Errorf("the lines: %+v %+v", lines[2], lines[1])
	}
}
