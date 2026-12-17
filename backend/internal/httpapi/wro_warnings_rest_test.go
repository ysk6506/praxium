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

// ADR-0250: the warnings of a run are made with its end, once, and the words of their causes are given to a caller who may inspect the source and to no other.

func wroServer(t *testing.T, role access.Role, warnings []ingestsvc.Warning) *irEnv {
	t.Helper()
	return wroServerOf(t, role, func(r *ingestsvc.Run) { r.Warnings = warnings })
}

// wroServerOf is the server of a run that succeeded, with the run changed by edit.
func wroServerOf(t *testing.T, role access.Role, edit func(r *ingestsvc.Run)) *irEnv {
	t.Helper()
	f := cfvNewFake(cfvProblems)
	r := irRun(7, "src_inventory", "succeeded")
	r.Report = irReport(cseReport)
	edit(&r)
	f.irPut(r)
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	grants := []access.Grant{{ID: "g-1", SubjectID: "test-user", SubjectKind: access.SubjectPerson, Role: access.RoleViewer, GrantedAt: at, MaxGrade: access.GradeConfidential,
		Scope: access.Scope{Members: []access.Member{{Kind: access.MemberSource, ID: "src_inventory"}}}}}
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: []access.Role{role}}, Ingest: f,
		Clock: kernel.NewManualClock(irStart), IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test",
		Grants: &grStore{grants: grants, clock: kernel.NewManualClock(at)}})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}
}

// [REQ-1810] [REQ-1811]
func TestWroTheWarningsOfARunAreGivenByTheRunAndTheListAndTheirWordsOnlyToWhoMayInspect(t *testing.T) {
	warnings := []ingestsvc.Warning{
		ingestsvc.GraphCopyWarning("falkordb_query_failed", "ERR out of memory"),
		{Code: "example_reason", Dataset: "ds_servers", CauseCode: "example_reason", Cause: "some values were left out"},
	}
	src := func(e *irEnv, path string) []any {
		r := e.sscGet(path)
		if r.status != 200 {
			t.Fatalf("%s: %d %s", path, r.status, r.body)
		}
		data := r.json(t)["data"]
		if list, ok := data.([]any); ok {
			data = list[0]
		}
		return data.(map[string]any)["warnings"].([]any)
	}
	for _, path := range []string{"/v1/sync-runs/R-000007", "/v1/sync-runs"} {
		seen := src(wroServer(t, access.RoleOperator, warnings), path)
		first, second := seen[0].(map[string]any), seen[1].(map[string]any)
		cause, _ := first["cause"].(map[string]any)
		other, _ := second["cause"].(map[string]any)
		if len(seen) != 2 || first["code"] != "graph_copy_failed" || first["dataset"] != nil || cause["shown"] != true || cause["text"] != "ERR out of memory" || cause["code"] != "falkordb_query_failed" ||
			second["dataset"] != "ds_servers" || other["text"] != "some values were left out" {
			t.Errorf("%s: an operator of the source is given %v", path, seen)
		}
		hidden := src(wroServer(t, access.RoleViewer, warnings), path)
		first, second = hidden[0].(map[string]any), hidden[1].(map[string]any)
		cause, _ = first["cause"].(map[string]any)
		other, _ = second["cause"].(map[string]any)
		if len(hidden) != 2 || first["code"] != "graph_copy_failed" || cause["shown"] != false || cause["text"] != nil || cause["code"] != "falkordb_query_failed" ||
			second["dataset"] != "ds_servers" || other["shown"] != false || other["text"] != nil {
			t.Errorf("%s: a viewer is given %v", path, hidden)
		}
	}
	if none := src(wroServer(t, access.RoleViewer, nil), "/v1/sync-runs/R-000007"); len(none) != 0 {
		t.Errorf("a run with no warning has %v", none)
	}
}
