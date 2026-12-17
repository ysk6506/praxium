package httpapi_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of the routes of the sources and of their runs (ADR-0135) over a fake service of the runs. Their refusals are in
// ingestrest_refusal_test.go.

const irStartBody = `{"kg":"main","source_id":"src_inventory","accept":["first_apply"]}`

// [REQ-716] [REQ-717] [REQ-719]
// Each of the six routes answers, for an operator, what the contract declares for it: the status, the Location of a start, and a body
// that fits its schema to the last field. A start asks the service with what the body says and writes one audit line; so does a cancel.
func TestIngestRestEveryRouteAnswersWhatTheContractSays(t *testing.T) {
	fake := irNewFake()
	fake.sources = irSources()
	fake.irPut(irRun(7, "src_inventory", "succeeded"))
	e := irServer(t, fake, access.RoleOperator)

	r := e.irPost("/v1/sync-runs", irStartBody, "key-00000001")
	e.irFits("POST", "/v1/sync-runs", r)
	data := irData(t, r)
	if r.status != http.StatusAccepted || r.header.Get("Location") != "/v1/sync-runs/R-000008" || data["id"] != "R-000008" || data["stage"] != "receiving" ||
		data["ended_at"] != nil || data["end"] != nil || data["source_id"] != "src_inventory" || r.header.Get("X-Trace-Id") == "" {
		t.Fatalf("a start: %d %v %s", r.status, r.header, r.body)
	}
	if len(fake.starts) != 1 || fake.starts[0].KG != "main" || fake.starts[0].Source != "src_inventory" || !slices.Equal(fake.starts[0].Accept, []string{"first_apply"}) {
		t.Errorf("the service was started with %+v", fake.starts)
	}
	for _, word := range []string{"owner", "lease", "attempt", "secret", "password"} {
		if strings.Contains(strings.ToLower(string(r.body)), word) {
			t.Errorf("the answer of a start holds %q: %s", word, r.body)
		}
	}

	r = e.get("/v1/sync-runs/R-000008")
	e.irFits("GET", "/v1/sync-runs/{run_id}", r)
	if r.status != http.StatusOK || irData(t, r)["id"] != "R-000008" {
		t.Errorf("a read of the run: %d %s", r.status, r.body)
	}

	r = e.irPost("/v1/sync-runs/R-000008:cancel", "", "key-00000002")
	e.irFits("POST", "/v1/sync-runs/{run_id}:cancel", r)
	if r.status != http.StatusAccepted || irData(t, r)["cancel_asked_at"] == nil || irData(t, r)["stage"] != "receiving" || len(fake.cancels) != 1 || fake.cancels[0] != 8 {
		t.Errorf("a cancel: %d %s %v", r.status, r.body, fake.cancels)
	}
	if lines := e.irAudits(); len(lines) != 2 || lines[0]["event"] != "sync_run_started" || lines[0]["run_id"] != "R-000008" || lines[0]["actor"] != "test-user" ||
		lines[0]["source_id"] != "src_inventory" || lines[1]["event"] != "sync_run_cancel_asked" || lines[1]["run_id"] != "R-000008" || lines[1]["trace_id"] != r.header.Get("X-Trace-Id") {
		t.Errorf("the audit lines of a start and a cancel: %v", lines)
	}

	r = e.get("/v1/sync-runs")
	e.irFits("GET", "/v1/sync-runs", r)
	if r.status != http.StatusOK || len(r.json(t)["data"].([]any)) != 2 {
		t.Errorf("the list of runs: %d %s", r.status, r.body)
	}
	r = e.get("/v1/sources")
	e.irFits("GET", "/v1/sources", r)
	if r.status != http.StatusOK || len(r.json(t)["data"].([]any)) != 2 {
		t.Errorf("the list of sources: %d %s", r.status, r.body)
	}
	r = e.get("/v1/sources/src_inventory")
	e.irFits("GET", "/v1/sources/{source_id}", r)
	if r.status != http.StatusOK || irData(t, r)["id"] != "src_inventory" {
		t.Errorf("a read of the source: %d %s", r.status, r.body)
	}
}

// [REQ-718]
// Each of the eight roles gets what the role table says of it: the reads need a role that reads (all but the ingester), the start and
// the cancel need run_sources, which only the operator holds (an administrator does not); a caller refused reaches the service not at all,
// and a caller with no token is refused for it.
func TestIngestRestEachRoleMayDoWhatTheRoleTableSays(t *testing.T) {
	for _, role := range access.Roles() {
		fake := irNewFake()
		fake.sources = irSources()
		fake.irPut(irRun(7, "src_inventory", "receiving"))
		e := irServer(t, fake, role)
		reads, runs := http.StatusOK, http.StatusForbidden
		if !role.IncludesRead() {
			reads = http.StatusForbidden
		}
		if role == access.RoleOperator {
			runs = http.StatusAccepted
		}
		for _, target := range []string{"/v1/sources", "/v1/sources/src_inventory", "/v1/sync-runs", "/v1/sync-runs/R-000007"} {
			if r := e.get(target); r.status != reads {
				t.Errorf("%s reads %s with %d, want %d", role, target, r.status, reads)
			}
		}
		if r := e.irPost("/v1/sync-runs", irStartBody, "key-00000001"); r.status != runs {
			t.Errorf("%s starts a run with %d, want %d", role, r.status, runs)
		}
		if r := e.irPost("/v1/sync-runs/R-000007:cancel", "", "key-00000002"); r.status != runs {
			t.Errorf("%s cancels a run with %d, want %d", role, r.status, runs)
		}
		if runs == http.StatusForbidden && (len(fake.starts) != 0 || len(fake.cancels) != 0 || len(e.irAudits()) != 0) {
			t.Errorf("%s was refused and still reached the service: %v %v", role, fake.starts, fake.cancels)
		}
	}
	e := irServer(t, irNewFake(), access.RoleOperator)
	for _, smp := range []sample{{method: "GET", target: "/v1/sources"}, {method: "GET", target: "/v1/sync-runs/R-000007"}, {method: "POST", target: "/v1/sync-runs", body: irStartBody},
		{method: "POST", target: "/v1/sync-runs/R-000007:cancel"}} {
		if r := e.send(smp, false); r.status != http.StatusUnauthorized {
			t.Errorf("%s %s without a token: %d", smp.method, smp.target, r.status)
		}
	}
}

// [REQ-716]
// A start that is taken twice with one Idempotency-Key is one run: the second answer is the first, said again, and the service is not
// asked again; the same key with another body, no key, and a key that is too short are refused. A refusal is not kept, so the key of a
// start that was refused can be used again.
func TestIngestRestAStartTakenTwiceWithOneKeyIsOneRun(t *testing.T) {
	fake := irNewFake()
	e := irServer(t, fake, access.RoleOperator)
	first := e.irPost("/v1/sync-runs", irStartBody, "key-00000001")
	second := e.irPost("/v1/sync-runs", irStartBody, "key-00000001")
	if first.status != http.StatusAccepted || second.status != http.StatusAccepted || irData(t, first)["id"] != irData(t, second)["id"] ||
		second.header.Get("Idempotent-Replayed") != "true" || len(fake.starts) != 1 || len(e.irAudits()) != 1 {
		t.Errorf("one key twice: %d %d %s %s starts=%d audits=%d", first.status, second.status, first.body, second.body, len(fake.starts), len(e.irAudits()))
	}
	e.irFits("POST", "/v1/sync-runs", second)
	other := e.irPost("/v1/sync-runs", `{"kg":"main","source_id":"src_inventory"}`, "key-00000001")
	if other.status != http.StatusConflict || other.code(t) != "conflict.idempotency_key_reused" || len(fake.starts) != 1 {
		t.Errorf("the key with another body: %d %s", other.status, other.body)
	}
	if r := e.irPost("/v1/sync-runs", irStartBody, ""); r.status != http.StatusBadRequest || r.code(t) != "invalid_input.idempotency_key_required" {
		t.Errorf("a start with no key: %d %s", r.status, r.body)
	}
	if r := e.irPost("/v1/sync-runs", irStartBody, "short"); r.status != http.StatusBadRequest || r.code(t) != "invalid_input.idempotency_key_required" {
		t.Errorf("a start with a key that is too short: %d %s", r.status, r.body)
	}
	fake.irFailing("Start", 0, &ingestsvc.OpenRunError{Existing: 7})
	if r := e.irPost("/v1/sync-runs", irStartBody, "key-00000009"); r.status != http.StatusConflict {
		t.Fatalf("a start refused: %d %s", r.status, r.body)
	}
	fake.irFailing("Start", 0, nil)
	if r := e.irPost("/v1/sync-runs", irStartBody, "key-00000009"); r.status != http.StatusAccepted || len(fake.starts) != 3 {
		t.Errorf("the key of a refused start used again: %d %s", r.status, r.body)
	}
}

// [REQ-716]
// A cancel that is taken twice with one Idempotency-Key asks the service once. A run that is over is not canceled (409 with the stage it
// ended in), and the service is not asked; a run that ends between the read and the cancel is refused the same way.
func TestIngestRestACancelIsKeptOnceAndRefusedForARunThatIsOver(t *testing.T) {
	fake := irNewFake()
	fake.irPut(irRun(7, "src_inventory", "receiving"))
	fake.irPut(irRun(8, "src_inventory", "succeeded"))
	e := irServer(t, fake, access.RoleOperator)
	first := e.irPost("/v1/sync-runs/R-000007:cancel", "", "key-00000001")
	second := e.irPost("/v1/sync-runs/R-000007:cancel", "", "key-00000001")
	if first.status != http.StatusAccepted || second.status != http.StatusAccepted || second.header.Get("Idempotent-Replayed") != "true" || len(fake.cancels) != 1 || len(e.irAudits()) != 1 {
		t.Errorf("a cancel twice with one key: %d %d cancels=%v audits=%d", first.status, second.status, fake.cancels, len(e.irAudits()))
	}
	over := e.irPost("/v1/sync-runs/R-000008:cancel", "", "key-00000002")
	e.irFits("POST", "/v1/sync-runs/{run_id}:cancel", over)
	if over.status != http.StatusConflict || over.code(t) != "conflict.state_not_allowed" || irParams(t, over)["stage"] != "succeeded" || len(fake.cancels) != 1 {
		t.Errorf("a cancel of a run that is over: %d %s", over.status, over.body)
	}
	fake.irFailing("Cancel", 0, kernel.Errorf(ingestsvc.CodeRunStage, "the run ended in the meantime"))
	race := e.irPost("/v1/sync-runs/R-000007:cancel", "", "key-00000003")
	if race.status != http.StatusConflict || race.code(t) != "conflict.state_not_allowed" || irParams(t, race)["id"] != "R-000007" {
		t.Errorf("a run that ended between the read and the cancel: %d %s", race.status, race.body)
	}
}

// [REQ-717] [REQ-718]
// The meta of a run and of a source says what the caller may do: an operator may cancel a run that is going on, nobody may cancel one
// that is over (conflict.state), a caller who is not an operator may not (forbidden.role); the same for the start of a source.
func TestIngestRestTheMetaSaysWhatTheCallerMayDo(t *testing.T) {
	fake := irNewFake()
	fake.sources = irSources()
	fake.irPut(irRun(7, "src_inventory", "receiving"))
	fake.irPut(irRun(8, "src_inventory", "failed"))
	action := func(e *irEnv, target, name string) map[string]any {
		t.Helper()
		r := e.get(target)
		actions, _ := r.json(t)["meta"].(map[string]any)["allowed_actions"].([]any)
		if r.status != http.StatusOK {
			t.Fatalf("%s: %d %s", target, r.status, r.body)
		}
		for _, a := range actions {
			if a.(map[string]any)["action"] == name {
				return a.(map[string]any)
			}
		}
		t.Fatalf("%s: no action %s in %s", target, name, r.body)
		return nil
	}
	operator, viewer := irServer(t, fake, access.RoleOperator), irServer(t, fake, access.RoleViewer)
	if a := action(operator, "/v1/sync-runs/R-000007", "cancel"); a["allowed"] != true || a["reason_code"] != nil {
		t.Errorf("an operator, a run going on: %v", a)
	}
	if a := action(operator, "/v1/sync-runs/R-000007", "rerun"); a["allowed"] != false || a["reason_code"] != "conflict.state" {
		t.Errorf("an operator, rerun of a run going on: %v", a)
	}
	if a := action(operator, "/v1/sync-runs/R-000008", "cancel"); a["allowed"] != false || a["reason_code"] != "conflict.state" {
		t.Errorf("an operator, a run that is over: %v", a)
	}
	if a := action(operator, "/v1/sync-runs/R-000008", "rerun"); a["allowed"] != true || a["reason_code"] != nil {
		t.Errorf("an operator, rerun of a run that is over: %v", a)
	}
	if a := action(viewer, "/v1/sync-runs/R-000007", "cancel"); a["allowed"] != false || a["reason_code"] != "forbidden.role" {
		t.Errorf("a viewer, a run going on: %v", a)
	}
	if a := action(viewer, "/v1/sync-runs/R-000008", "rerun"); a["allowed"] != false || a["reason_code"] != "forbidden.role" {
		t.Errorf("a viewer, rerun of a run that is over: %v", a)
	}
	if a := action(operator, "/v1/sources/src_inventory", "start"); a["allowed"] != true {
		t.Errorf("an operator, a source: %v", a)
	}
	if a := action(viewer, "/v1/sources/src_inventory", "start"); a["allowed"] != false || a["reason_code"] != "forbidden.role" {
		t.Errorf("a viewer, a source: %v", a)
	}
}

// [REQ-717]
// The list of runs is cut by the page the service gives and goes on by a cursor that holds the last run; it has no total. The filters
// reach the service as they were written, a page is never longer than the service's page whatever the limit, and a cursor of another query
// is not taken.
func TestIngestRestTheListOfRunsIsCutAndContinuedByACursor(t *testing.T) {
	fake := irNewFake()
	for no := int64(1); no <= 5; no++ {
		fake.irPut(irRun(no, []string{"src_a", "src_b"}[no%2], []string{"succeeded", "receiving"}[no%2]))
	}
	e := irServer(t, fake, access.RoleViewer)
	ids := func(r reply) []float64 {
		t.Helper()
		var out []float64
		for _, item := range r.json(t)["data"].([]any) {
			ref := item.(map[string]any)["id"].(string)
			no, err := strconv.ParseFloat(strings.TrimPrefix(ref, "R-"), 64)
			if err != nil {
				t.Fatalf("a run id is R- and a number: %s", ref)
			}
			out = append(out, no)
		}
		return out
	}
	page := func(target string) (reply, string) {
		t.Helper()
		r := e.get(target)
		e.irFits("GET", "/v1/sync-runs", r)
		meta := r.json(t)["meta"].(map[string]any)["result_complete"].(map[string]any)
		next, _ := meta["next_cursor"].(string)
		if meta["total"] != nil || meta["truncated"] != false || meta["reason"] != nil || meta["returned"] != float64(len(ids(r))) || meta["has_more"] != (next != "") {
			t.Errorf("the result_complete of %s: %v", target, meta)
		}
		return r, next
	}
	r, cursor := page("/v1/sync-runs?limit=2")
	if !slices.Equal(ids(r), []float64{5, 4}) || cursor == "" {
		t.Fatalf("the first page: %v %q", ids(r), cursor)
	}
	r, cursor2 := page("/v1/sync-runs?limit=2&cursor=" + cursor)
	if !slices.Equal(ids(r), []float64{3, 2}) || cursor2 == "" || fake.lists[len(fake.lists)-1].Before != 4 {
		t.Fatalf("the second page: %v %q %+v", ids(r), cursor2, fake.lists[len(fake.lists)-1])
	}
	r, last := page("/v1/sync-runs?limit=2&cursor=" + cursor2)
	if !slices.Equal(ids(r), []float64{1}) || last != "" {
		t.Errorf("the last page: %v %q", ids(r), last)
	}
	page("/v1/sync-runs?limit=500")
	if got := fake.lists[len(fake.lists)-1].Limit; got != ingestsvc.MaxPage {
		t.Errorf("a limit of 500 reached the service as %d, a page is %d at most", got, ingestsvc.MaxPage)
	}
	r, _ = page("/v1/sync-runs?filter[kg][equals]=main&filter[source_id][equals]=src_a&filter[stage][in]=receiving,succeeded")
	got := fake.lists[len(fake.lists)-1]
	if got.KG != "main" || got.Source != "src_a" || !slices.Equal(got.Stages, []string{"receiving", "succeeded"}) || !slices.Equal(ids(r), []float64{4, 2}) {
		t.Errorf("the filters: %+v %v", got, ids(r))
	}
	page("/v1/sync-runs?filter[stage][equals]=succeeded")
	if got := fake.lists[len(fake.lists)-1]; !slices.Equal(got.Stages, []string{"succeeded"}) {
		t.Errorf("the filter on one stage: %+v", got)
	}
	if r := e.get("/v1/sync-runs?limit=2&filter[source_id][equals]=src_a&cursor=" + cursor); r.status != http.StatusBadRequest || r.code(t) != "invalid_input.cursor_invalid" {
		t.Errorf("a cursor of another query: %d %s", r.status, r.body)
	}
}

// [REQ-717]
// What cannot be a filter, a cursor or a page of the list of runs is refused with its own code and the service is not asked: a stage
// that is none, a value that is empty or too many for an equals, an id that is no id of a source, a field, an operation, a sort or a
// field list that the list does not have, and a cursor that is not one of this list, forged or cut.
func TestIngestRestTheListOfRunsRefusesWhatItCannotRead(t *testing.T) {
	fake := irNewFake()
	fake.irPut(irRun(7, "src_a", "succeeded"))
	fake.irPut(irRun(6, "src_a", "succeeded")) // a page that is full and has no run after it gets no cursor, so the first page needs a run after it
	e := irServer(t, fake, access.RoleViewer)
	_, cursor := func() (reply, string) {
		r := e.get("/v1/sync-runs?limit=1")
		next, _ := r.json(t)["meta"].(map[string]any)["result_complete"].(map[string]any)["next_cursor"].(string)
		return r, next
	}()
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	forge := func(id string) string {
		body["i"] = id
		out, _ := json.Marshal(body)
		return base64.RawURLEncoding.EncodeToString(out)
	}
	before := len(fake.lists)
	for target, code := range map[string]string{
		"/v1/sync-runs?filter[stage][equals]=nothing":       "invalid_input.param_invalid",
		"/v1/sync-runs?filter[stage][in]=receiving,nothing": "invalid_input.param_invalid",
		"/v1/sync-runs?filter[kg][equals]=":                 "invalid_input.param_invalid",
		"/v1/sync-runs?filter[kg][equals]=a,b":              "invalid_input.param_invalid",
		"/v1/sync-runs?filter[source_id][equals]=Not%20Id":  "invalid_input.param_invalid",
		"/v1/sync-runs?filter[colour][equals]=red":          "invalid_input.filter_field_unknown",
		"/v1/sync-runs?filter[kg][prefix]=m":                "invalid_input.filter_op_unknown",
		"/v1/sync-runs?sort=colour":                         "invalid_input.sort_field_unknown",
		"/v1/sync-runs?fields=colour":                       "invalid_input.fields_unknown",
		"/v1/sync-runs?limit=0":                             "invalid_input.limit_invalid",
		"/v1/sync-runs?colour=red":                          "invalid_input.param_unknown",
		"/v1/sync-runs?cursor=not-a-cursor":                 "invalid_input.cursor_invalid",
		"/v1/sync-runs?limit=1&cursor=" + forge("abc"):      "invalid_input.cursor_invalid",
		"/v1/sync-runs?limit=1&cursor=" + forge("0"):        "invalid_input.cursor_invalid",
	} {
		r := e.get(target)
		e.irFits("GET", "/v1/sync-runs", r)
		if r.status != http.StatusBadRequest || r.code(t) != code {
			t.Errorf("%s: %d %s, want %s", target, r.status, r.body, code)
		}
	}
	if len(fake.lists) != before {
		t.Errorf("the service was asked %d times for lists that were refused", len(fake.lists)-before)
	}
	if r := e.get("/v1/sync-runs?limit=1&cursor=" + forge("7")); r.status != http.StatusOK {
		t.Errorf("a cursor that holds a run number: %d %s", r.status, r.body)
	}
}

// [REQ-717]
// The sources are listed in the closed grammar of the lists (filter by the adapter, sort by the name, fields, a cursor) and read one by
// one with the run each had last, and they show no more than the contract names: no address, no database, no name of a secret.
func TestIngestRestTheSourcesAreListedAndReadWithoutHowTheyAreReached(t *testing.T) {
	fake := irNewFake()
	fake.sources = irSources()
	e := irServer(t, fake, access.RoleViewer)
	names := func(target string) []string {
		t.Helper()
		r := e.get(target)
		e.irFits("GET", "/v1/sources", r)
		var out []string
		for _, item := range r.json(t)["data"].([]any) {
			out = append(out, item.(map[string]any)["id"].(string))
		}
		return out
	}
	if got := names("/v1/sources"); !slices.Equal(got, []string{"src_billing", "src_inventory"}) {
		t.Errorf("the sources by their names: %v", got)
	}
	if got := names("/v1/sources?sort=-name"); !slices.Equal(got, []string{"src_inventory", "src_billing"}) {
		t.Errorf("the sources by their names, downwards: %v", got)
	}
	if got := names("/v1/sources?filter[adapter][equals]=postgres"); !slices.Equal(got, []string{"src_billing"}) {
		t.Errorf("the sources of one adapter: %v", got)
	}
	// a list cut to some fields is not the whole of the schema of an item, so it is not held to it
	r := e.get("/v1/sources?limit=1&fields=id,name")
	first := r.json(t)["data"].([]any)[0].(map[string]any)
	if len(first) != 2 || r.json(t)["meta"].(map[string]any)["result_complete"].(map[string]any)["next_cursor"] == nil {
		t.Errorf("a page of two fields: %v", r.json(t))
	}
	one := irData(t, e.get("/v1/sources/src_inventory"))
	run := one["last_run"].(map[string]any)
	if one["adapter"] != "http" || run["id"] != "R-000007" || run["stage"] != "succeeded" || one["datasets"].([]any)[0].(map[string]any)["id"] != "ds_servers" || len(one) != 13 {
		t.Errorf("a source with a run: %v", one)
	}
	billing := irData(t, e.get("/v1/sources/src_billing"))
	if billing["last_run"] != nil || billing["disabled"] != true || len(billing["datasets"].([]any)) != 0 {
		t.Errorf("a source with no run: %v", billing)
	}
	if r := e.get("/v1/sources/src_inventory?colour=red"); r.status != http.StatusBadRequest || r.code(t) != "invalid_input.param_unknown" {
		t.Errorf("a read of a source with a parameter: %d %s", r.status, r.body)
	}
}

// [REQ-716] [REQ-717]
// The lists the contract pins to the service are the service's: the reasons a start may accept and the stages of a run.
func TestIngestRestTheContractNamesTheReasonsAndStagesOfTheService(t *testing.T) {
	schemas := contractTree()["components"].(map[string]any)["schemas"].(map[string]any)
	words := func(list []any) []string {
		var out []string
		for _, w := range list {
			out = append(out, w.(string))
		}
		return out
	}
	accept := schemas["SyncRunStart"].(map[string]any)["properties"].(map[string]any)["accept"].(map[string]any)["items"].(map[string]any)["enum"].([]any)
	if got := words(accept); !slices.Equal(got, ingestsvc.AcceptCodes()) {
		t.Errorf("the reasons the contract lets a start accept: %v, the service takes %v", got, ingestsvc.AcceptCodes())
	}
	if got := words(schemas["SyncRunStage"].(map[string]any)["enum"].([]any)); !slices.Equal(got, ingestsvc.StageNames()) {
		t.Errorf("the stages of the contract: %v, the runner has %v", got, ingestsvc.StageNames())
	}
}

// [REQ-717] [REQ-653]
// A run that is over says how it ended: a failure by its class, its code and its words; a run a safeguard stopped by its code alone
// (it ends as canceled, with ingest_guard_stop); a run that succeeded by nothing (the end is there, with each of the three null). A run
// going on has no end, and a run that was started with no reason accepted has an accept that is an empty list, not null.
func TestIngestRestARunThatIsOverSaysHowItEnded(t *testing.T) {
	fake := irNewFake()
	failed := irRun(1, "src_a", "failed")
	failed.End = ingestsvc.End{Class: "config", Code: "ingest_definitions_changed", Reason: "a definition or a setting is not one the run can go on with: fix it and run again"}
	stopped := irRun(2, "src_a", "canceled")
	stopped.End = ingestsvc.End{Code: "ingest_guard_stop"}
	stopped.Accept = nil
	fake.irPut(failed)
	fake.irPut(stopped)
	fake.irPut(irRun(3, "src_a", "succeeded"))
	fake.irPut(irRun(4, "src_a", "applying"))
	e := irServer(t, fake, access.RoleViewer)
	end := func(no string) any {
		t.Helper()
		r := e.get("/v1/sync-runs/R-00000" + no)
		e.irFits("GET", "/v1/sync-runs/{run_id}", r)
		return irData(t, r)["end"]
	}
	if got := end("1").(map[string]any); got["class"] != "config" || got["code"] != "ingest_definitions_changed" || got["reason"] == nil {
		t.Errorf("a run that failed: %v", got)
	}
	if got := end("2").(map[string]any); got["class"] != nil || got["code"] != "ingest_guard_stop" || got["reason"] != nil {
		t.Errorf("a run a safeguard stopped: %v", got)
	}
	if got := end("3").(map[string]any); got["class"] != nil || got["code"] != nil || got["reason"] != nil {
		t.Errorf("a run that succeeded: %v", got)
	}
	if got := end("4"); got != nil {
		t.Errorf("a run going on has an end: %v", got)
	}
	if accept := irData(t, e.get("/v1/sync-runs/R-000002"))["accept"].([]any); len(accept) != 0 {
		t.Errorf("the accept of a run that accepted nothing: %v", accept)
	}
}
