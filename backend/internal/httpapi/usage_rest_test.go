package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/lineage"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The history of who reads what over REST (ADR-0201): the reads of the KG are lines of the audit record, the history and the unread are made from them,
// and what-depends says who a change reaches. The accounts, the types and the queries are made up.

func usageLines(t *testing.T, log access.AuditLog, action string) []access.AuditEntry {
	t.Helper()
	out, err := log.Query(context.Background(), access.AuditQuery{Action: action})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func fits(t *testing.T, w *kgWorld, method, template string, r reply) {
	t.Helper()
	if err := contractValidator(t).ValidateResponse(method, template, r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Errorf("%s %s: %v: %s", method, template, err, r.body)
	}
}

// [REQ-186] [REQ-189]
// A read of the KG over REST is a line of the audit record that says which types and attributes it read and no value; a read that was refused is not.
// The history route sums the lines by caller and what was read, only the admin and the auditor read it, and the answer fits the contract.
func TestRESTReadsAreInTheRecordAndSummedByTheHistory(t *testing.T) {
	audit := access.NewMemoryAuditLog(0, nil)
	w := buildKGWorld(t, kgOptions{audit: audit}, access.RoleAdmin)
	server := w.firstOf("PhysicalServer")
	before := len(usageLines(t, audit, access.ActionRESTRead))
	w.post("/v1/kgs/main/objects:search", `{"object_type":"PhysicalServer","attributes":[{"name":"model","op":"equals","values":["M1"]}],"limit":2}`)
	w.get("/v1/kgs/main/objects/" + server)
	w.get("/v1/kgs/main/objects/" + server + "/links")
	if r := w.post("/v1/kgs/main/objects:search", `{"object_type":"NoSuchType"}`); r.status < 400 {
		t.Fatalf("a refused read: %d", r.status)
	}
	lines := usageLines(t, audit, access.ActionRESTRead)
	if len(lines)-before != 3 {
		t.Fatalf("three reads were answered, three lines were written: %d", len(lines)-before)
	}
	find, get := lines[2], lines[1]
	if rs := access.ParseReads(find.Detail); len(rs) == 0 || rs[0].Type != "PhysicalServer" || strings.Join(rs[0].Attributes, ",") != "model" || find.Actor != "test-user" ||
		find.TargetID != "find" || find.KG != "main" || find.Outcome != access.OutcomeOK {
		t.Errorf("the find: %+v", find)
	}
	if rs := access.ParseReads(get.Detail); len(rs) != 1 || len(rs[0].Attributes) == 0 || get.TargetID != "get" {
		t.Errorf("the get: %+v", get)
	}
	if strings.Contains(fmt.Sprint(lines), "M1") {
		t.Errorf("no value of a condition or of an attribute in the record: %+v", lines)
	}

	r := w.get("/v1/usage-records")
	fits(t, w, "GET", "/v1/usage-records", r)
	rows := r.json(t)["data"].([]any)
	var sawAttr, sawType bool
	for _, e := range rows {
		m := e.(map[string]any)
		sawAttr = sawAttr || m["kind"] == "attribute" && m["object_type"] == "PhysicalServer" && m["attribute"] == "model" && m["channel"] == "rest" && m["actor"] == "test-user"
		sawType = sawType || m["kind"] == "type" && m["object_type"] == "PhysicalServer"
	}
	if r.status != 200 || !sawAttr || !sawType {
		t.Fatalf("the history: %d %s", r.status, r.body)
	}
	if win := r.json(t)["meta"].(map[string]any)["window"].(map[string]any); win["lines_read"] == nil || win["truncated"] != false {
		t.Errorf("the window of the answer: %v", win)
	}
	r = w.get("/v1/usage-records?filter[kind][equals]=attribute&days=7")
	fits(t, w, "GET", "/v1/usage-records", r)
	for _, e := range r.json(t)["data"].([]any) {
		if e.(map[string]any)["kind"] != "attribute" {
			t.Errorf("the filter: %s", r.body)
		}
	}
	for _, bad := range []string{"/v1/usage-records?days=0", "/v1/usage-records?days=x", "/v1/usage-records?since=yesterday", "/v1/usage-records?colour=red"} {
		if got := w.get(bad); got.status != 400 {
			t.Errorf("%s: %d", bad, got.status)
		}
	}
	viewer := buildKGWorld(t, kgOptions{audit: audit})
	if r = viewer.get("/v1/usage-records"); r.status != 403 {
		t.Errorf("a viewer reads no history: %d", r.status)
	}
	noRecord := buildKGWorld(t, kgOptions{}, access.RoleAdmin)
	if r = noRecord.get("/v1/usage-records"); r.status != 404 {
		t.Errorf("a server with no record has no history: %d", r.status)
	}
}

// flapKGSource is the store of the world with a scripted light change line.
type flapKGSource struct {
	*graph.ScratchStore
	lines func() []graph.LightChange
}

func (s flapKGSource) LightChanges(_ context.Context, _ graph.KGID, after int64, _ int) ([]graph.LightChange, error) {
	var out []graph.LightChange
	for _, l := range s.lines() {
		if l.Seq > after {
			out = append(out, l)
		}
	}
	return out, nil
}

// [REQ-189]
// The route of the flapping states counts the states that turned over and over by type and attribute; the operator, the auditor and the admin read it, a
// viewer does not.
func TestTheFlappingStatesRoute(t *testing.T) {
	var servers []graph.ObjectID
	w := buildKGWorld(t, kgOptions{wrap: func(s *graph.ScratchStore) httpapi.KGSource {
		return flapKGSource{s, func() []graph.LightChange {
			var lines []graph.LightChange
			for n, m := range []string{"on", "off", "on", "off", "on", "off"} {
				lines = append(lines, graph.LightChange{Seq: int64(n + 1), Object: servers[0], AttrNo: graph.AttrServerPower, ValueMark: m})
			}
			lines = append(lines, graph.LightChange{Seq: 1, Object: servers[1], AttrNo: graph.AttrServerPower, ValueMark: "on"})
			return lines
		}}
	}}, access.RoleOperator)
	found := w.post("/v1/kgs/main/objects:search", `{"object_type":"PhysicalServer","limit":2,"shape":"items"}`).json(t)["data"].([]any)
	for _, it := range found {
		parsed, err := kernel.ParseID[graph.ObjectKind](it.(map[string]any)["object_id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, parsed)
	}
	r := w.get("/v1/kgs/main/flapping-states?changes=1000")
	fits(t, w, "GET", "/v1/kgs/{kg}/flapping-states", r)
	meta := r.json(t)["meta"].(map[string]any)
	groups, _ := r.json(t)["data"].([]any)
	if r.status != 200 || len(groups) != 1 || meta["flapping_states"] != 1.0 {
		t.Fatalf("the flapping: %d %s", r.status, r.body)
	}
	if g := groups[0].(map[string]any); g["object_type"] != "PhysicalServer" || g["objects"] != 1.0 || g["flips"] != 4.0 {
		t.Errorf("the group: %v", g)
	}
	if r = w.get("/v1/kgs/main/flapping-states?min_flips=5"); r.json(t)["meta"].(map[string]any)["flapping_states"] != 0.0 {
		t.Errorf("five flips are asked for: %s", r.body)
	}
	for _, bad := range []string{"?changes=0", "?changes=x", "?colour=red", "?min_flips=-1"} {
		if got := w.get("/v1/kgs/main/flapping-states" + bad); got.status != 400 {
			t.Errorf("%s: %d", bad, got.status)
		}
	}
	if viewer := buildKGWorld(t, kgOptions{}); viewer.get("/v1/kgs/main/flapping-states").status != 403 {
		t.Errorf("a viewer reads no flapping")
	}
}

// qFake is the service of the saved queries with the documents of two queries.
type qFake struct {
	httpapi.QueryService
}

func (qFake) SavedQueries(context.Context) ([]httpapi.SavedQueryInfo, error) {
	return []httpapi.SavedQueryInfo{
		{ID: "server-names", Doc: json.RawMessage(`{"id":"server-names","sql":"SELECT name FROM physical_server"}`)},
		{ID: "rack-count", Doc: json.RawMessage(`{"id":"rack-count","sql":"SELECT count(*) FROM rack"}`)},
	}, nil
}

type usageEnv struct {
	*irEnv
	audit *access.MemoryAuditLog
}

func usageServer(t *testing.T, roles ...access.Role) *usageEnv {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	f := diNewFake()
	f.graph = lineage.SampleGraph(13, diSet)
	clock := kernel.NewManualClock(time.Date(2030, 3, 1, 12, 0, 0, 0, time.UTC))
	audit := access.NewMemoryAuditLog(0, clock.Now)
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: roles}, Clock: clock, IDs: kernel.NewSequentialIDs(),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test", DefinitionItems: f, Audit: audit, SavedQueries: qFake{}})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &usageEnv{irEnv: &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}, audit: audit}
}

func (e *usageEnv) read(action, actor, tool string, ago time.Duration, reads ...access.TypeRead) {
	e.t.Helper()
	err := e.audit.Append(context.Background(), access.AuditEntry{At: time.Date(2030, 3, 1, 12, 0, 0, 0, time.UTC).Add(-ago), Actor: actor, ActorKind: "system_account", Action: action,
		TargetKind: "tool", TargetID: tool, KG: "main", Outcome: access.OutcomeOK, Detail: map[string]any{access.ReadsKey: access.ReadsDetail(reads)}})
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *usageEnv) called(actor, id string, ago time.Duration) {
	e.t.Helper()
	err := e.audit.Append(context.Background(), access.AuditEntry{At: time.Date(2030, 3, 1, 12, 0, 0, 0, time.UTC).Add(-ago), Actor: actor, Action: access.ActionQueryAudit,
		TargetKind: "saved_query", TargetID: id, Outcome: access.OutcomeOK})
	if err != nil {
		e.t.Fatal(err)
	}
}

// [REQ-186]
// what-depends says, besides the types a change reaches, who reads them: the callers and the saved queries (whether called in the window or not). Only
// the admin and the auditor get it; a viewer gets the impact alone and the answer says so. The window is the days asked for.
func TestWhatDependsSaysWhoReadsWhatItReaches(t *testing.T) {
	day := 24 * time.Hour
	e := usageServer(t, access.RoleAdmin)
	e.read(access.ActionMCPRead, "agent-1", "kg_get", 2*day, access.TypeRead{Type: "PhysicalServer", Attributes: []string{"name"}})
	e.read(access.ActionRESTRead, "ada", "find", 3*day, access.TypeRead{Type: "Rack", Attributes: []string{"name"}})
	e.read(access.ActionMCPRead, "old-agent", "kg_get", 90*day, access.TypeRead{Type: "PhysicalServer", Attributes: []string{"name"}})
	e.called("agent-2", "server-names", day)
	body := `{"target":{"kind":"column","source":"src_inventory","dataset":"ds_servers","column":"hostname"},"action":"delete"}`
	r := e.irPost("/v1/definitions-lineage/what-depends", body, "")
	e.irFits("POST", "/v1/definitions-lineage/what-depends", r)
	data := r.json(t)["data"].(map[string]any)
	readers, _ := data["readers"].(map[string]any)
	if r.status != 200 || readers == nil || r.json(t)["meta"].(map[string]any)["readers_included"] != true {
		t.Fatalf("the answer: %d %s", r.status, r.body)
	}
	cons := readers["consumers"].([]any)
	if len(cons) != 1 || cons[0].(map[string]any)["actor"] != "agent-1" || cons[0].(map[string]any)["attributes"].([]any)[0] != "PhysicalServer.name" {
		t.Errorf("the callers a change of the server name reaches (not the rack reader, not the one of 90 days ago): %v", cons)
	}
	qs := readers["saved_queries"].([]any)
	if len(qs) != 1 || qs[0].(map[string]any)["id"] != "server-names" || qs[0].(map[string]any)["calls"] != 1.0 || qs[0].(map[string]any)["callers"].([]any)[0] != "agent-2" {
		t.Errorf("the saved queries: %v", qs)
	}
	// a wider window brings the old caller in; a window that is not a number is refused
	wide := e.irPost("/v1/definitions-lineage/what-depends", strings.Replace(body, `"action":"delete"`, `"action":"delete","usage_days":120`, 1), "")
	e.irFits("POST", "/v1/definitions-lineage/what-depends", wide)
	if n := len(wide.json(t)["data"].(map[string]any)["readers"].(map[string]any)["consumers"].([]any)); n != 2 {
		t.Errorf("a window of 120 days holds both callers: %d", n)
	}
	if bad := e.irPost("/v1/definitions-lineage/what-depends", strings.Replace(body, `"action":"delete"`, `"action":"delete","usage_days":-1`, 1), ""); bad.status != 422 {
		t.Errorf("a window below a day: %d %s", bad.status, bad.body)
	}

	viewer := usageServer(t, access.RoleViewer)
	r = viewer.irPost("/v1/definitions-lineage/what-depends", body, "")
	viewer.irFits("POST", "/v1/definitions-lineage/what-depends", r)
	if _, has := r.json(t)["data"].(map[string]any)["readers"]; r.status != 200 || has || r.json(t)["meta"].(map[string]any)["readers_included"] != false {
		t.Errorf("a viewer gets the impact and no history: %d %s", r.status, r.body)
	}
}

// [REQ-189]
// The unread list: the types, attributes and feeds of the definitions that no caller read in the window; a saved query that was called counts as reading
// what its text names.
func TestTheUnreadItemsOfTheDefinitions(t *testing.T) {
	day := 24 * time.Hour
	e := usageServer(t, access.RoleAuditor)
	r := e.get("/v1/unread-items")
	e.irFits("GET", "/v1/unread-items", r)
	// ADR-0253: one list with a row for each type, attribute or feed; kind says which and status whether it is known that nobody read it
	rows := r.json(t)["data"].([]any)
	of := func(kind string) (found []map[string]any) {
		for _, x := range rows {
			if row := x.(map[string]any); row["kind"] == kind && row["status"] == "unread" {
				found = append(found, row)
			}
		}
		return found
	}
	if feeds := of("feed"); r.status != 200 || len(feeds) != 1 || feeds[0]["feed_id"] != "f_servers" || len(of("object_type")) == 0 || of("object_type")[0]["object_type"] != "PhysicalServer" {
		t.Fatalf("nothing is read: %d %s", r.status, r.body)
	}
	e.called("agent-2", "server-names", day)
	r = e.get("/v1/unread-items?days=30")
	e.irFits("GET", "/v1/unread-items", r)
	if rows = r.json(t)["data"].([]any); len(of("object_type")) != 0 || len(of("feed")) != 0 {
		t.Errorf("the saved query that reads the servers was called: %s", r.body)
	}
	if window := r.json(t)["meta"].(map[string]any)["window"].(map[string]any); window["lines_read"] != 1.0 || window["ad_hoc_statements"] != 0.0 {
		t.Errorf("the window in meta: %v", window)
	}
	if r = e.get("/v1/unread-items?days=0"); r.status != 400 {
		t.Errorf("a window below a day: %d", r.status)
	}
	if v := usageServer(t, access.RoleViewer); v.get("/v1/unread-items").status != 403 {
		t.Errorf("a viewer reads no history")
	}
}

// readLines is the lines of the REST reads of the record, the oldest first, as route and the types they say were read.
func readLines(t *testing.T, audit access.AuditLog) []access.AuditEntry {
	t.Helper()
	lines := usageLines(t, audit, access.ActionRESTRead)
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return lines
}

// [REQ-186] [REQ-189]
// Every read of the KG that gives data is in the read record, by every route that gives it: the questions sent by POST as well as the GET forms, the
// check of values, the reachable set and the difference of two versions (ADR-0209). A type that is only read by them is not "read by nobody".
func TestEveryReadOfTheKGIsInTheReadRecord(t *testing.T) {
	audit := access.NewMemoryAuditLog(0, nil)
	reads := &scriptedReads{}
	w := buildKGWorld(t, kgOptions{audit: audit, reads: reads})
	rack := sampleRackID
	for _, call := range []struct{ path, body string }{
		{"/v1/kgs/main/objects:search", `{"object_type":"Rack"}`},
		{"/v1/kgs/main/queries:reach", `{"object_id":"` + rack + `","link_types":["LOCATED_IN"]}`},
		{"/v1/kgs/main/value-checks", `{"object_id":"` + rack + `","expected":{"name":"nobody-calls-it-this"}}`},
	} {
		if r := w.post(call.path, call.body); r.status != 200 {
			t.Fatalf("%s: %d %s", call.path, r.status, r.body)
		}
	}
	for _, path := range []string{"/v1/kgs/main/objects/" + rack, "/v1/kgs/main/objects/" + rack + "/links"} {
		if r := w.get(path); r.status != 200 {
			t.Fatalf("%s: %d %s", path, r.status, r.body)
		}
	}
	// a read that was refused is not in the record
	if r := w.post("/v1/kgs/main/value-checks", `{"object_id":"obj_00000000000000000000000000000000","expected":{"name":"x"}}`); r.status != 404 {
		t.Fatalf("a refused check: %d", r.status)
	}
	got := map[string]access.AuditEntry{}
	for _, l := range readLines(t, audit) {
		got[l.TargetID] = l
	}
	if len(readLines(t, audit)) != 5 {
		t.Errorf("the five answered reads are in the record, the refused one is not: %+v", readLines(t, audit))
	}
	reach := got["reach"]
	if rs := access.ParseReads(reach.Detail); len(rs) != 2 || rs[0].Type != "Rack" || rs[1].Type != "Site" || reach.KG != "main" || reach.Outcome != access.OutcomeOK {
		t.Errorf("the reachable set: %+v", reach)
	}
	if _, ok := got["expect"]; !ok {
		t.Errorf("the check of values is in the record: %+v", got)
	}
	if _, ok := got["find"]; !ok {
		t.Errorf("the question of find by POST is in the record: %+v", got)
	}
}

// [REQ-186] [REQ-130]
// The difference of two versions is in the read record with the object types it showed and the attributes whose values came back.
func TestTheDifferenceOfTwoVersionsIsInTheReadRecord(t *testing.T) {
	audit := access.NewMemoryAuditLog(0, nil)
	w := newVersionWorldWith(t, audit)
	r := w.get(w.diffPath(w.v1, w.v2, "?shape=items"))
	if r.status != 200 {
		t.Fatalf("diff = %d %s", r.status, r.body)
	}
	lines := readLines(t, audit)
	if len(lines) != 1 || lines[0].TargetID != "diff" {
		t.Fatalf("one line for the diff: %+v", lines)
	}
	var sawServer, sawModel bool
	for _, rd := range access.ParseReads(lines[0].Detail) {
		sawServer = sawServer || rd.Type == "PhysicalServer"
		for _, a := range rd.Attributes {
			sawModel = sawModel || a == "model"
		}
	}
	if !sawServer || !sawModel {
		t.Errorf("the types and attributes of the diff: %+v", lines[0].Detail)
	}
	if strings.Contains(fmt.Sprint(lines[0].Detail), "M2") {
		t.Errorf("no value in the record: %+v", lines[0].Detail)
	}
}
