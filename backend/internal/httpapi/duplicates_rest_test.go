package httpapi_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The candidates for duplicates over REST (ADR-0242 decision 5, REQ-1702). The world is the small one of the KG routes with two candidates: a pair of servers
// and a pair of a server and a rack (which stands for a pair of which a caller reads one object and not the other).

type duplicateWorld struct {
	*kgWorld
	store      *duplicates.MemStore
	two, mixed string
}

func newDuplicateWorld(t *testing.T, opts kgOptions, roles ...access.Role) *duplicateWorld {
	t.Helper()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	mem := duplicates.NewMemStore()
	w := &duplicateWorld{store: mem}
	server, _ := fx.Reg.ObjectTypeByName("PhysicalServer")
	mk := func(a, b graph.ObjectID, score float64) duplicates.Candidate {
		if a.String() > b.String() {
			a, b = b, a
		}
		return duplicates.Candidate{ID: duplicates.CandidateID(server.ID.String(), a, b), Type: server.ID.String(), A: a, B: b, Verdict: model.VerdictPossiblySame, Score: score,
			Evidence: []duplicates.Evidence{{Name: "management_address", ValueHash: "h1"}}, Sources: []string{"src-inventory"}, State: duplicates.StateOpen, FirstSeq: 1, LastSeq: 2}
	}
	two := mk(fx.ServerID("SN-000000"), fx.ServerID("SN-000001"), 0.9)
	mixed := mk(fx.ServerID("SN-000002"), fx.RackID(fx.SiteID("S00"), "R00"), 0.5)
	w.two, w.mixed = two.ID, mixed.ID
	opts.duplicates = func(kg graph.KG) kgread.DuplicateBook {
		for _, c := range []duplicates.Candidate{two, mixed} {
			if err := mem.Upsert(context.Background(), kg.ID, c); err != nil {
				t.Fatal(err)
			}
		}
		return mem
	}
	w.kgWorld = buildKGWorld(t, opts, roles...)
	return w
}

// [REQ-1702]
// The list answers the likeliest first with the grammar of the lists (filters, fields, a total that says how it relates) and every answer fits the contract.
func TestTheListOfCandidatesAnswersByTheGrammarOfTheLists(t *testing.T) {
	w := newDuplicateWorld(t, kgOptions{calls: httpapi.Limits{Burst: 1000}})
	v := contractValidator(t)
	check := func(r reply, template string, status int) map[string]any {
		t.Helper()
		if r.status != status {
			t.Fatalf("status %d, want %d: %s", r.status, status, r.body)
		}
		if err := v.ValidateResponse(http.MethodGet, template, r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
			t.Fatalf("%v\n%s", err, r.body)
		}
		return r.json(t)
	}
	const list = "/v1/kgs/main/duplicate-candidates"
	body := check(w.get(list), "/v1/kgs/{kg}/duplicate-candidates", 200)
	items := body["data"].([]any)
	rc := body["meta"].(map[string]any)["result_complete"].(map[string]any)
	if len(items) != 2 || rc["total"].(float64) != 2 || rc["total_relation"] != "eq" || items[0].(map[string]any)["candidate_id"] != w.two {
		t.Fatalf("the list: %s", w.get(list).body)
	}
	first := items[0].(map[string]any)
	if first["object_type"] != "PhysicalServer" || first["verdict"] != "possibly_same" || len(first["objects"].([]any)) != 2 {
		t.Fatalf("the item: %+v", first)
	}
	if strings.Contains(string(w.get(list).body), "192.0.2") {
		t.Fatal("the list holds a value")
	}
	page := w.get(list + "?limit=1&fields=candidate_id,score").json(t) // a selection of fields is not the whole item the contract describes
	cut := page["data"].([]any)[0].(map[string]any)
	next := page["meta"].(map[string]any)["result_complete"].(map[string]any)["next_cursor"].(string)
	if len(cut) != 2 || next == "" {
		t.Fatalf("fields and cursor: %+v", page)
	}
	second := w.get(list + "?limit=1&fields=candidate_id,score&cursor=" + url.QueryEscape(next)).json(t)
	if got := second["data"].([]any)[0].(map[string]any)["candidate_id"]; got != w.mixed {
		t.Fatalf("the second page is %v, want the pair with the rack", got)
	}
	for q, want := range map[string]int{"filter[min_score][equals]=0.8": 1, "filter[object_type][equals]=Rack": 0, "filter[state][equals]=stale": 0, "filter[source_id][equals]=src-inventory": 2,
		"filter[evidence][equals]=management_address": 2} {
		got := check(w.get(list+"?"+q), "/v1/kgs/{kg}/duplicate-candidates", 200)["data"].([]any)
		if len(got) != want {
			t.Fatalf("%s: %d candidates, want %d", q, len(got), want)
		}
	}
	for q, code := range map[string]string{"sort=score": "invalid_input.sort_field_unknown", "filter[colour][equals]=red": "invalid_input.filter_field_unknown", "filter[min_score][equals]=2": "invalid_input.param_invalid",
		"cursor=bad": "invalid_input.cursor_invalid", "filter[object_type][equals]=Nope": "invalid_input.field"} {
		if r := w.get(list + "?" + q); r.status < 400 || r.status > 422 || r.json(t)["code"] != code {
			t.Fatalf("%s: %d %s, want %s", q, r.status, r.body, code)
		}
	}
}

// [REQ-1702]
// One candidate is read with its objects and the values of its evidence; a candidate with an object the caller cannot read is not found, and the scan state and the rescan answer.
func TestOneCandidateAndTheScanAreReadAndRescanned(t *testing.T) {
	w := newDuplicateWorld(t, kgOptions{calls: httpapi.Limits{Burst: 1000}}, access.RoleOperator)
	v := contractValidator(t)
	r := w.get("/v1/kgs/main/duplicate-candidates/" + w.two)
	if r.status != 200 {
		t.Fatalf("one: %d %s", r.status, r.body)
	}
	if err := v.ValidateResponse(http.MethodGet, "/v1/kgs/{kg}/duplicate-candidates/{candidate_id}", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatal(err)
	}
	if got := w.get("/v1/kgs/main/duplicate-candidates/dc-nothing"); got.status != 404 {
		t.Fatalf("a candidate that is not there: %d", got.status)
	}
	scan := w.get("/v1/kgs/main/duplicate-scans")
	if scan.status != 200 {
		t.Fatalf("scan: %d %s", scan.status, scan.body)
	}
	if err := v.ValidateResponse(http.MethodGet, "/v1/kgs/{kg}/duplicate-scans", scan.status, scan.header.Get("Content-Type"), scan.headers, scan.body); err != nil {
		t.Fatal(err)
	}
	ask := w.post("/v1/kgs/main/duplicate-scans:rescan", `{"object_type":"PhysicalServer"}`)
	if ask.status != 202 {
		t.Fatalf("rescan: %d %s", ask.status, ask.body)
	}
	if err := v.ValidateResponse(http.MethodPost, "/v1/kgs/{kg}/duplicate-scans:rescan", ask.status, ask.header.Get("Content-Type"), ask.headers, ask.body); err != nil {
		t.Fatal(err)
	}
	if bad := w.post("/v1/kgs/main/duplicate-scans:rescan", `{"object_type":"Nope"}`); bad.status != 422 {
		t.Fatalf("an unknown type: %d %s", bad.status, bad.body)
	}
	if st := w.get("/v1/kgs/main/duplicate-scans").json(t)["data"].(map[string]any); len(st["rescans"].([]any)) != 1 {
		t.Fatalf("the rescan is waiting: %+v", st)
	}
}

// [REQ-1702]
// A caller whose grants read the servers but not the racks sees the pair of servers and nothing of the pair with a rack, not even in the count.
func TestACallerWhoReadsOneObjectOfAPairSeesNoCandidate(t *testing.T) {
	w := newDuplicateWorld(t, kgOptions{calls: httpapi.Limits{Burst: 1000}, grants: serversOnly()})
	got := w.get("/v1/kgs/main/duplicate-candidates").json(t)
	items := got["data"].([]any)
	rc := got["meta"].(map[string]any)["result_complete"].(map[string]any)
	if len(items) != 1 || items[0].(map[string]any)["candidate_id"] != w.two || rc["total"].(float64) != 1 {
		t.Fatalf("a caller who reads servers only: %+v", got)
	}
	if r := w.get("/v1/kgs/main/duplicate-candidates/" + w.mixed); r.status != 404 {
		t.Fatalf("the pair with a rack: %d %s", r.status, r.body)
	}
}

// serversOnly is the grants of a viewer who reads the servers and nothing else.
func serversOnly() access.GrantStore {
	at := time.Date(2030, 1, 2, 2, 0, 0, 0, time.UTC)
	store := &grStore{clock: kernel.NewManualClock(at.Add(time.Hour))}
	store.grants = append(store.grants, access.Grant{ID: "g-1", SubjectID: "test-user", SubjectKind: access.SubjectPerson, Role: access.RoleViewer, MaxGrade: access.GradeOpen,
		Scope: access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "PhysicalServer"}}}, GrantedBy: "root", GrantedAt: at})
	return store
}
