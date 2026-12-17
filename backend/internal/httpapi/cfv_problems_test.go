package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The route of the record problems of a source of a KG and the reasons of the safeguards in the answer of a run (ADR-0154). Every helper and
// type here starts with cfv. cfvFake has the method the route asks for (RecordProblems) and cfvAuthorizer the one of the port it is
// (Decide); no other test file of the folder declares or calls either name. The problems, the sources and the KG are made up.

const cfvRoute = "/v1/kgs/{kg}/sources/{source_id}/record-problems"

// cfvFake is the fake service of the runs with the record problems of one source of the KG: the problems in their order, read a page at a
// time from the place a page ends at, as the store reads them.
type cfvFake struct {
	*irFake
	problems []ingestsvc.RecordProblem
	queries  []ingestsvc.ProblemQuery
}

func cfvNewFake(problems []ingestsvc.RecordProblem) *cfvFake {
	f := &cfvFake{irFake: irNewFake(), problems: append([]ingestsvc.RecordProblem{}, problems...)}
	f.sources = irSources()
	sort.Slice(f.problems, func(i, j int) bool {
		a, b := f.problems[i], f.problems[j]
		return a.Dataset+"\x00"+a.Key+"\x00"+a.Field+"\x00"+a.Kind+"\x00"+a.Reason < b.Dataset+"\x00"+b.Key+"\x00"+b.Field+"\x00"+b.Kind+"\x00"+b.Reason
	})
	return f
}

// cfvGroup is the dataset, key, field and kind of a problem, in the order of the problems.
func cfvGroup(p ingestsvc.RecordProblem) string {
	return p.Dataset + "\x00" + p.Key + "\x00" + p.Field + "\x00" + p.Kind
}

func (f *cfvFake) RecordProblems(_ context.Context, kg, source string, q ingestsvc.ProblemQuery) (ingestsvc.ProblemPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	if err := q.Validate(); err != nil {
		return ingestsvc.ProblemPage{}, err
	}
	if kg != "main" && kg != irKG {
		return ingestsvc.ProblemPage{}, kernel.Errorf(graph.CodeKGNotFound, "no KG %s", kg)
	}
	page := ingestsvc.ProblemPage{Total: -1, Attached: source == "src_inventory"}
	if source != "src_inventory" && source != "src_billing" {
		return ingestsvc.ProblemPage{}, kernel.Errorf(kernel.CodeNotFound, "no source %s", source)
	}
	var list []ingestsvc.RecordProblem
	for _, p := range f.problems {
		if page.Attached && (len(q.Kinds) == 0 || cfvContains(q.Kinds, p.Kind)) {
			list = append(list, p)
		}
	}
	if q.Count {
		page.Total = len(list)
	}
	from, given := 0, 0
	if a := q.After; a != nil {
		at := a.Dataset + "\x00" + a.Key + "\x00" + a.Field + "\x00" + a.Kind
		for from < len(list) && (cfvGroup(list[from]) < at || (cfvGroup(list[from]) == at && given < a.Given)) {
			if cfvGroup(list[from]) == at {
				given++
			}
			from++
		}
	}
	end := min(len(list), from+q.Limit)
	page.Problems = list[from:end]
	if end < len(list) {
		last := list[end-1]
		next := &ingestsvc.ProblemPlace{Dataset: last.Dataset, Key: last.Key, Field: last.Field, Kind: last.Kind}
		for i := end - 1; i >= 0 && cfvGroup(list[i]) == cfvGroup(last); i-- {
			next.Given++
		}
		page.Next = next
	}
	return page, nil
}

func cfvContains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// cfvField is a field of the data of an answer, as JSON with its keys sorted.
func cfvField(t *testing.T, body []byte, field string) string {
	t.Helper()
	var doc struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(doc.Data[field])
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// cfvProblems are the problems of src_inventory: a key of two parts, and three problems of one field and kind of one record.
var cfvProblems = []ingestsvc.RecordProblem{
	{Dataset: "ds_servers", Key: "SV-0002", Field: "serial", Kind: "missing_identity", Reason: "no serial"},
	{Dataset: "ds_servers", Key: "SV-0001", Field: "name", Kind: "source_conflict", Reason: `attribute name of the object web-01: "b" lost`},
	{Dataset: "ds_servers", Key: "SV-0001", Field: "name", Kind: "source_conflict", Reason: `attribute name of the object web-01: "a" lost`},
	{Dataset: "ds_servers", Key: "SV-0001", Field: "name", Kind: "source_conflict", Reason: `attribute name of the object web-01: "c" lost`},
	{Dataset: "ds_racks", Key: "RK-1\x1fA", Field: "", Kind: "duplicate_key", Reason: "twice"},
	{Dataset: "ds_servers", Key: "SV-0003", Field: "power_state", Kind: "invalid_value", Reason: "not a state"},
}

// cfvAuthorizer allows only the abilities it is given: a caller who may read the definitions and the runs but not the KG.
type cfvAuthorizer struct{ allow access.Ability }

func (a cfvAuthorizer) Decide(_ access.Subject, ab access.Ability, _ access.Target) access.Decision {
	if ab == a.allow {
		return access.Decision{Allowed: true}
	}
	return access.Decision{ReasonCode: access.ReasonForbiddenRole}
}

// cfvServer is irServer with the authorizer given (nil is the role table).
func cfvServer(t *testing.T, svc httpapi.IngestService, authz access.Authorizer, roles ...access.Role) *irEnv {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{
		Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: roles}, Authorizer: authz, Ingest: svc,
		Clock: kernel.NewManualClock(irStart), IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}
}

// cfvList reads a page of the list and holds its answer to the contract.
func cfvList(e *irEnv, target string) (reply, map[string]any) {
	e.t.Helper()
	r := e.send(sample{method: http.MethodGet, target: target}, true)
	e.irFits(http.MethodGet, cfvRoute, r)
	return r, r.json(e.t)
}

// cfvMeta is result_complete of an answer.
func cfvMeta(body map[string]any) map[string]any {
	meta, _ := body["meta"].(map[string]any)
	out, _ := meta["result_complete"].(map[string]any)
	return out
}

// cfvLines is the problems of an answer, a line each.
func cfvLines(body map[string]any) []string {
	var out []string
	items, _ := body["data"].([]any)
	for _, it := range items {
		p, _ := it.(map[string]any)
		out = append(out, strings.Join([]string{p["dataset"].(string), p["key"].(string), p["field"].(string), p["kind"].(string), p["reason"].(string)}, "/"))
	}
	return out
}

// [REQ-776] [REQ-652]
func TestCfvTheRecordProblemsOfASourceComeAPageAtATimeAndTheCursorGoesOnWithoutAGapOrATwice(t *testing.T) {
	f := cfvNewFake(cfvProblems)
	e := cfvServer(t, f, nil, access.RoleViewer)
	base := "/v1/kgs/main/sources/src_inventory/record-problems"
	_, whole := cfvList(e, base)
	all := cfvLines(whole)
	if len(all) != len(cfvProblems) || cfvMeta(whole)["total"] != float64(len(cfvProblems)) || cfvMeta(whole)["next_cursor"] != nil {
		t.Fatalf("the whole list: %v %v", all, cfvMeta(whole))
	}
	if all[0] != "ds_racks/RK-1|A//duplicate_key/twice" {
		t.Errorf("the key of two parts is %q", all[0])
	}
	for _, limit := range []string{"1", "2", "4"} {
		var got []string
		target := base + "?limit=" + limit
		for pages := 0; target != ""; pages++ {
			_, body := cfvList(e, target)
			got = append(got, cfvLines(body)...)
			meta := cfvMeta(body)
			if (pages == 0) != (meta["total"] != nil) {
				t.Errorf("limit %s, page %d: the total is %v", limit, pages, meta["total"])
			}
			target = ""
			if next, ok := meta["next_cursor"].(string); ok {
				target = base + "?limit=" + limit + "&cursor=" + url.QueryEscape(next)
			}
			if pages > len(cfvProblems) {
				t.Fatal("the pages do not end")
			}
		}
		if strings.Join(got, "\n") != strings.Join(all, "\n") {
			t.Errorf("the pages of %s hold\n%s", limit, strings.Join(got, "\n"))
		}
	}
	// the kind filters the list and the total, and the cursor of one filter is not taken with another
	_, conflicts := cfvList(e, base+"?filter[kind][equals]=source_conflict&limit=2")
	if len(cfvLines(conflicts)) != 2 || cfvMeta(conflicts)["total"] != float64(3) {
		t.Fatalf("the conflicts: %v %v", cfvLines(conflicts), cfvMeta(conflicts))
	}
	cursor := url.QueryEscape(cfvMeta(conflicts)["next_cursor"].(string))
	if _, more := cfvList(e, base+"?filter[kind][equals]=source_conflict&limit=2&cursor="+cursor); len(cfvLines(more)) != 1 ||
		!strings.Contains(cfvLines(more)[0], `"c" lost`) {
		t.Errorf("the next page of the conflicts: %v", cfvLines(more))
	}
	_, both := cfvList(e, base+"?filter[kind][in]=duplicate_key,invalid_value")
	if cfvMeta(both)["total"] != float64(2) {
		t.Errorf("two kinds: %v", cfvLines(both))
	}
	refused := map[string]string{
		base + "?limit=2&cursor=" + cursor:                                  "invalid_input.cursor_invalid",
		base + "?cursor=not-a-cursor":                                       "invalid_input.cursor_invalid",
		"/v1/kgs/main/sources/src_billing/record-problems?cursor=" + cursor: "invalid_input.cursor_invalid",
		base + "?limit=1001":                                                "invalid_input.limit_invalid",
		base + "?filter[kind][equals]=no_such_kind":                         "invalid_input.param_invalid",
		base + "?filter[kind][in]=source_conflict,nothing":                  "invalid_input.param_invalid",
		base + "?filter[dataset][equals]=ds_servers":                        "invalid_input.filter_field_unknown",
		"/v1/kgs/main/sources/src_unknown/record-problems":                  "not_found.resource",
		"/v1/kgs/kg-00000000000000aa/sources/src_inventory/record-problems": "not_found.resource",
	}
	for target, code := range refused {
		r, body := cfvList(e, target)
		if body["code"] != code {
			t.Errorf("%s: %d %s", target, r.status, r.body)
		}
	}
	// a source of the definitions that is not put to the KG has no problem
	if _, none := cfvList(e, "/v1/kgs/main/sources/src_billing/record-problems"); len(cfvLines(none)) != 0 || cfvMeta(none)["total"] != float64(0) {
		t.Errorf("a source not put to the KG: %v", none)
	}
}

// [REQ-776]
func TestCfvTheRecordProblemsAreReadByTheRoleThatReadsTheKGAndNotByTheReadOfTheRuns(t *testing.T) {
	target := "/v1/kgs/main/sources/src_inventory/record-problems"
	f := cfvNewFake(cfvProblems)
	for name, e := range map[string]*irEnv{
		"an ingester":                         cfvServer(t, f, nil, access.RoleIngester),
		"one who reads the definitions alone": cfvServer(t, f, cfvAuthorizer{allow: access.AbilityReadDefinitions}, access.RoleViewer),
	} {
		r, body := cfvList(e, target)
		params, _ := body["params"].(map[string]any)
		if r.status != http.StatusForbidden || body["code"] != "permission.role_missing" || len(params["required"].([]any)) != 1 || params["required"].([]any)[0] != "read" {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	if n := len(f.queries); n != 0 {
		t.Errorf("a caller refused asked the service %d times", n)
	}
	// one who reads the KG reads them
	for _, role := range []access.Role{access.RoleViewer, access.RoleOperator, access.RoleAuditor} {
		if r, _ := cfvList(cfvServer(t, f, nil, role), target); r.status != http.StatusOK {
			t.Errorf("%s: %d %s", role, r.status, r.body)
		}
	}
	// a server without the service, or with one that does not read the problems, says it has no service
	for name, svc := range map[string]httpapi.IngestService{"no service": nil, "a service without the problems": irNewFake()} {
		if r, body := cfvList(cfvServer(t, svc, nil, access.RoleViewer), target); r.status != http.StatusServiceUnavailable || body["code"] != "server.feature_disabled" {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
}

// [REQ-994] [REQ-736]
func TestCfvARunGivesTheReasonsOfTheSafeguardsWhetherTheyStoppedItOrLetItGoOn(t *testing.T) {
	f := irNewFake()
	went := irRun(8, "src_inventory", "succeeded")
	went.Guard = []ingestsvc.GuardReason{{Code: "definitions_changed"}, {Code: "incomplete", Datasets: 3, LeftOut: 1, SeenOnly: 1}}
	stopped := irRun(9, "src_inventory", "canceled")
	stopped.End = ingestsvc.End{Code: "ingest_guard_stop"}
	stopped.Guard = []ingestsvc.GuardReason{{Code: "mass_loss", Type: "PhysicalServer", Closed: 8, Live: 10, Stop: true},
		{Code: "mass_loss", Type: "Rack", Closed: 600, Stop: true}}
	f.irPut(went)
	f.irPut(stopped)
	f.irPut(irRun(10, "src_inventory", "receiving"))
	e := cfvServer(t, f, nil, access.RoleViewer)
	want := map[string]string{
		"/v1/sync-runs/R-000008": `[{"closed":null,"code":"definitions_changed","datasets":null,"left_out":null,"live":null,"seen_only":null,"stop":false,"type":null},` +
			`{"closed":null,"code":"incomplete","datasets":3,"left_out":1,"live":null,"seen_only":1,"stop":false,"type":null}]`,
		"/v1/sync-runs/R-000009": `[{"closed":8,"code":"mass_loss","datasets":null,"left_out":null,"live":10,"seen_only":null,"stop":true,"type":"PhysicalServer"},` +
			`{"closed":600,"code":"mass_loss","datasets":null,"left_out":null,"live":null,"seen_only":null,"stop":true,"type":"Rack"}]`,
		"/v1/sync-runs/R-000010": `[]`,
	}
	for target, guard := range want {
		r := e.send(sample{method: http.MethodGet, target: target}, true)
		e.irFits(http.MethodGet, "/v1/sync-runs/{run_id}", r)
		if got := cfvField(t, r.body, "guard"); got != guard {
			t.Errorf("%s: the guard is\n%s\nnot\n%s", target, got, guard)
		}
	}
	list := e.send(sample{method: http.MethodGet, target: "/v1/sync-runs"}, true)
	e.irFits(http.MethodGet, "/v1/sync-runs", list)
	if !strings.Contains(string(list.body), `"code":"definitions_changed"`) {
		t.Errorf("the list of runs does not give the reasons: %s", list.body)
	}
}
