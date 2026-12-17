package httpapi_test

import (
	"bytes"
	"log/slog"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// ADR-0238: the cause of a failed run and the lines that could not be read are given to a caller who reads the whole KG, and to no other.

const cseReport = `{"at":"","datasets":[{"dataset":"ds_places","pages":1,"records":1,"unreadable":1,"skipped":0,"coverage":"complete","samples":{"shown":true,"count":1,"items":[` +
	`{"kind":"unreadable_line","line":3,"column":"row_id","code":"natural_key_empty","text":"natural_key_empty: the natural key column \"row_id\" is empty"}]}},` +
	`{"dataset":"ds_servers","pages":0,"records":0,"unreadable":0,"skipped":0,"coverage":"incomplete"}],` +
	`"problems":[],"other_sources":[],"warnings":[],"diff":{"fingerprint":"000000000000","tally":[]}}`

func cseServer(t *testing.T, role access.Role, grants ...access.Grant) *irEnv {
	t.Helper()
	f := cfvNewFake(cfvProblems)
	r := irRun(7, "src_inventory", "failed")
	r.End = ingestsvc.End{Class: "product", Code: "internal", Reason: "a fixed sentence", Cause: "the rebuild failed: a cell count differs"}
	r.Report = irReport(cseReport)
	r.Guard = []ingestsvc.GuardReason{{Code: "incomplete", Datasets: 2, LeftOut: 1, Stop: true}}
	f.irPut(r)
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range grants {
		grants[i].ID, grants[i].SubjectID, grants[i].SubjectKind, grants[i].Role, grants[i].GrantedAt = "g-"+itoa(int64(i+1)), "test-user", access.SubjectPerson, access.RoleViewer, at
		grants[i].MaxGrade = access.GradeConfidential
	}
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	cfg := httpapi.Config{
		Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: []access.Role{role}}, Ingest: f,
		Clock: kernel.NewManualClock(irStart), IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test",
	}
	if len(grants) > 0 {
		cfg.Grants = &grStore{grants: grants, clock: kernel.NewManualClock(at)}
	}
	srv, err := httpapi.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}
}

// [REQ-1423]
func TestCseTheCauseAndTheLinesOfARunAreGivenToWhoMayInspectTheSourceAndOthersAreToldTheyExist(t *testing.T) {
	read := func(e *irEnv) (map[string]any, map[string]any) {
		r := e.sscGet("/v1/sync-runs/R-000007")
		if r.status != 200 {
			t.Fatalf("the run: %d %s", r.status, r.body)
		}
		data := r.json(t)["data"].(map[string]any)
		cause, _ := data["end"].(map[string]any)["cause"].(map[string]any)
		return cause, data["report"].(map[string]any)["datasets"].([]any)[0].(map[string]any)["samples"].(map[string]any)
	}
	src := access.Member{Kind: access.MemberSource, ID: "src_inventory"}
	// an operator who has the source alone reads its cause: the rule is the one of the preview of a definition (inspect_sources and the source scope)
	cause, samples := read(cseServer(t, access.RoleOperator, access.Grant{Scope: access.Scope{Members: []access.Member{src}}}))
	items, _ := samples["items"].([]any)
	if cause["text"] != "the rebuild failed: a cell count differs" || cause["shown"] != true || cause["code"] != "internal" || samples["shown"] != true || len(items) != 1 ||
		items[0].(map[string]any)["column"] != "row_id" || items[0].(map[string]any)["code"] != "natural_key_empty" {
		t.Errorf("an operator of the source is given %v and %v", cause, samples)
	}
	// a viewer is told that there is a cause and how many lines, and is given neither
	cause, samples = read(cseServer(t, access.RoleViewer, access.Grant{Scope: access.Scope{Members: []access.Member{src}}}))
	items, _ = samples["items"].([]any)
	if cause["shown"] != false || cause["text"] != nil || cause["code"] != "internal" || samples["shown"] != false || samples["count"] != float64(1) || len(items) != 0 {
		t.Errorf("a viewer is given %v and %v", cause, samples)
	}
}

// [REQ-1425]
func TestCseAnIncompleteReasonNamesTheDatasetsTheReportShowsAsLeftOut(t *testing.T) {
	r := cseServer(t, access.RoleViewer, access.Grant{Scope: access.Scope{}}).sscGet("/v1/sync-runs/R-000007")
	if r.status != 200 {
		t.Fatalf("the run: %d %s", r.status, r.body)
	}
	guard := r.json(t)["data"].(map[string]any)["guard"].([]any)[0].(map[string]any)
	names, _ := guard["left_out_datasets"].([]any)
	if _, has := guard["seen_only_datasets"]; has || len(names) != 1 || names[0] != "ds_servers" {
		t.Errorf("the reason is %v", guard)
	}
}
