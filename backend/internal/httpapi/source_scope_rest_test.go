package httpapi_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// ADR-0213: the source scope of a grant covers the definition of a source and the runs of it (access-control.md 5-1), and the numbers of a run by type are
// those of the types the caller reads.

const sscTally = `{"at":"","datasets":[],"problems":[],"other_sources":[],"warnings":[],"diff":{"fingerprint":"000000000000","tally":[` +
	`{"kind":"object","type":"Rack","change":"added","rows":3},{"kind":"object","type":"PhysicalServer","change":"added","rows":5},{"kind":"link","type":"located_in","change":"added","rows":5}]}}`

func sscServer(t *testing.T, grants ...access.Grant) *irEnv {
	t.Helper()
	f := cfvNewFake(cfvProblems)
	for _, src := range []string{"src_inventory", "src_billing"} {
		r := irRun(map[string]int64{"src_inventory": 7, "src_billing": 8}[src], src, "succeeded")
		r.Report = irReport(sscTally)
		f.irPut(r)
	}
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range grants {
		grants[i].ID, grants[i].SubjectID, grants[i].SubjectKind, grants[i].Role, grants[i].GrantedAt = "g-"+itoa(int64(i+1)), "test-user", access.SubjectPerson, access.RoleViewer, at
		grants[i].MaxGrade = access.GradeOpen
	}
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{
		Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: []access.Role{access.RoleViewer}}, Ingest: f,
		Grants: &grStore{grants: grants, clock: kernel.NewManualClock(at)},
		Clock:  kernel.NewManualClock(irStart), IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}
}

func (e *irEnv) sscGet(target string) reply {
	e.t.Helper()
	return e.send(sample{method: http.MethodGet, target: target}, true)
}

func sscIDs(t *testing.T, r reply, key string) []string {
	t.Helper()
	var out []string
	for _, x := range r.json(t)["data"].([]any) {
		switch v := x.(map[string]any)[key].(type) {
		case string:
			out = append(out, v)
		case float64:
			out = append(out, itoa(int64(v)))
		}
	}
	return out
}

// [REQ-1232] A caller whose grant covers one source reads the definition and the runs of that source and nothing of another: the list leaves the other out and
// the detail of it is not found, as if it were not there.
func TestTheSourceScopeCoversTheDefinitionAndTheRunsOfASource(t *testing.T) {
	e := sscServer(t, access.Grant{Scope: access.Scope{Members: []access.Member{{Kind: access.MemberSource, ID: "src_inventory"}}}})
	if got := sscIDs(t, e.sscGet("/v1/sources"), "id"); len(got) != 1 || got[0] != "src_inventory" {
		t.Errorf("the sources: %v", got)
	}
	if r := e.sscGet("/v1/sources/src_inventory"); r.status != 200 {
		t.Errorf("the source in scope: %d %s", r.status, r.body)
	}
	if r := e.sscGet("/v1/sources/src_billing"); r.status != 404 {
		t.Errorf("the source out of scope: %d %s", r.status, r.body)
	}
	runs := e.sscGet("/v1/sync-runs")
	if runs.status != 200 {
		t.Fatalf("the runs: %d %s", runs.status, runs.body)
	}
	if got := sscIDs(t, runs, "id"); len(got) != 1 || got[0] != "R-000007" {
		t.Errorf("the runs: %v %s", got, runs.body)
	}
	if r := e.sscGet("/v1/sync-runs/R-000007"); r.status != 200 {
		t.Errorf("the run in scope: %d %s", r.status, r.body)
	}
	if r := e.sscGet("/v1/sync-runs/R-000008"); r.status != 404 {
		t.Errorf("the run out of scope: %d %s", r.status, r.body)
	}
	// a grant of a source in another KG does not hold for the runs of this one
	e = sscServer(t, access.Grant{Scope: access.Scope{KGs: []string{"other-kg"}, Members: []access.Member{{Kind: access.MemberSource, ID: "src_inventory"}}}})
	if r := e.sscGet("/v1/sync-runs/R-000007"); r.status != 404 {
		t.Errorf("the run of another KG: %d %s", r.status, r.body)
	}
}

// [REQ-1232] The record problems of a source are of the objects of the KG: only a caller that reads the whole KG and the source gets them, and a caller of
// the source alone or of some types is told that the whole read is what they need.
func TestRecordProblemsAreForTheCallerOfTheWholeKGAndTheSource(t *testing.T) {
	const target = "/v1/kgs/main/sources/src_inventory/record-problems"
	src := access.Member{Kind: access.MemberSource, ID: "src_inventory"}
	e := sscServer(t, access.Grant{Scope: access.Scope{Members: []access.Member{src}}})
	if r := e.sscGet(target); r.status != 403 || r.json(t)["code"] != "permission.not_in_scope" {
		t.Errorf("a caller of the source alone: %d %s", r.status, r.body)
	}
	e = sscServer(t, access.Grant{Scope: access.Scope{Members: []access.Member{src, {Kind: access.MemberType, ID: "Rack"}}}})
	if r := e.sscGet(target); r.status != 403 {
		t.Errorf("a caller of the source and some types: %d %s", r.status, r.body)
	}
	e = sscServer(t, access.Grant{Scope: access.Scope{Members: []access.Member{src}}}, access.Grant{Scope: access.Scope{}})
	if r := e.sscGet("/v1/kgs/main/sources/src_billing/record-problems"); r.status != 200 {
		t.Errorf("a whole grant is no source grant, but the role reads the definitions of any source with it: %d %s", r.status, r.body)
	}
	e = sscServer(t, access.Grant{Scope: access.Scope{Members: []access.Member{src}}})
	if r := e.sscGet("/v1/kgs/main/sources/src_billing/record-problems"); r.status != 404 {
		t.Errorf("a source out of scope: %d %s", r.status, r.body)
	}
}

// [REQ-1232] The rows by type of the report of a run are those of the types the caller reads: a caller of the source and of racks sees the racks of the
// tally, not the servers, and a link is judged by its two ends, so it is left out.
func TestTheTallyOfARunIsOfTheTypesTheCallerReads(t *testing.T) {
	src := access.Member{Kind: access.MemberSource, ID: "src_inventory"}
	tally := func(e *irEnv) []string {
		r := e.sscGet("/v1/sync-runs/R-000007")
		if r.status != 200 {
			t.Fatalf("the run: %d %s", r.status, r.body)
		}
		var out []string
		for _, x := range r.json(t)["data"].(map[string]any)["report"].(map[string]any)["diff"].(map[string]any)["tally"].([]any) {
			m := x.(map[string]any)
			out = append(out, m["kind"].(string)+" "+m["type"].(string))
		}
		return out
	}
	if got := tally(sscServer(t, access.Grant{Scope: access.Scope{Members: []access.Member{src, {Kind: access.MemberType, ID: "Rack"}}}})); len(got) != 1 || got[0] != "object Rack" {
		t.Errorf("the tally of a caller of racks: %v", got)
	}
	if got := tally(sscServer(t, access.Grant{Scope: access.Scope{Members: []access.Member{src}}})); len(got) != 0 {
		t.Errorf("a caller that reads no object sees no row of the tally: %v", got)
	}
	if got := tally(sscServer(t, access.Grant{Scope: access.Scope{}})); len(got) != 3 {
		t.Errorf("a caller of the whole KG sees all: %v", got)
	}
}
