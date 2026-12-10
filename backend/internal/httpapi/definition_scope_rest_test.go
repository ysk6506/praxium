package httpapi_test

import (
	"bytes"
	"log/slog"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/lineage"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// ADR-0213: the definition of a source is read by the source scope, in the list of items and in the lineage as in the list of sources.

func dscServer(t *testing.T, source string) *irEnv {
	t.Helper()
	f := diNewFake()
	f.graph = lineage.SampleGraph(13, diSet)
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	g := access.Grant{ID: "g-1", SubjectID: "test-user", SubjectKind: access.SubjectPerson, Role: access.RoleViewer, MaxGrade: access.GradeOpen, GrantedAt: at,
		Scope: access.Scope{Members: []access.Member{{Kind: access.MemberSource, ID: source}}}}
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: []access.Role{access.RoleViewer}}, DefinitionItems: f,
		Grants: &grStore{grants: []access.Grant{g}, clock: kernel.NewManualClock(at)},
		Clock:  kernel.NewManualClock(irStart), IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}
}

// [REQ-1232] A caller whose grant covers another source does not see the item of this source in the list or by its id, and the source of the lineage, the
// edges that touch it and the answers about it are left out; the grant of the source itself shows them.
func TestTheDefinitionOfASourceIsReadByTheSourceScope(t *testing.T) {
	names := func(e *irEnv) map[string]bool {
		r := e.get("/v1/definition-items")
		out := map[string]bool{}
		for _, x := range r.json(t)["data"].([]any) {
			out[x.(map[string]any)["name"].(string)] = true
		}
		return out
	}
	other := dscServer(t, "src_other")
	if got := names(other); got["src_inventory"] || !got["map_inventory"] {
		t.Errorf("the items of a caller of another source: %v", got)
	}
	if r := other.get("/v1/definition-items/item-0000000000000001"); r.status != 404 {
		t.Errorf("the item of a source out of scope: %d %s", r.status, r.body)
	}
	own := dscServer(t, "src_inventory")
	if got := names(own); !got["src_inventory"] {
		t.Errorf("the items of the caller of the source: %v", got)
	}
	if r := own.get("/v1/definition-items/item-0000000000000001"); r.status != 200 {
		t.Errorf("the item of the source in scope: %d %s", r.status, r.body)
	}

	nodes := func(e *irEnv) int {
		r := e.get("/v1/definitions-lineage")
		if r.status != 200 {
			t.Fatalf("the lineage: %d %s", r.status, r.body)
		}
		return len(r.json(t)["data"].(map[string]any)["nodes"].([]any))
	}
	if all, some := nodes(own), nodes(other); some >= all {
		t.Errorf("the nodes of the source are left out: %d of %d", some, all)
	}
	body := `{"target":{"kind":"column","source":"src_inventory","dataset":"ds_servers","column":"hostname"},"action":"delete"}`
	if r := other.irPost("/v1/definitions-lineage/what-depends", body, ""); r.status != 404 {
		t.Errorf("what depends on a column of a source out of scope: %d %s", r.status, r.body)
	}
	if r := own.irPost("/v1/definitions-lineage/what-depends", body, ""); r.status != 200 {
		t.Errorf("what depends on a column of the source in scope: %d %s", r.status, r.body)
	}
}
