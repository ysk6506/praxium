package main

import (
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/devauth"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The sources and the mappings are written the way every definition is: one route per kind and POST /v1/proposals for several, all through a proposal that the policy
// of the server may approve (ADR-0245). The names are made up (example.test, no real data).

func sdfNew(t *testing.T, solo bool, roles ...access.Role) *kdsServer {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	authn, err := devauth.New(devauth.Config{Mode: devauth.ModeDevelopment, Token: fakeToken, Roles: roles})
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	d := deps{clock: clock, ids: kernel.NewSequentialIDs()}
	dir := filepath.Join(t.TempDir(), "defs")
	items := &itemsDesk{dir: dir, d: d}
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: authn, Clock: clock, IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.DiscardHandler), Version: "test",
		Changes: changesDesk{dir: dir, d: d, records: &recordsHolder{}}, DefinitionKinds: kindsDesk{dir: dir, d: d, items: items}, DefinitionItems: items, SoloApproval: solo})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &kdsServer{t: t, handler: srv.Handler()}
}

var sdfAll = []access.Role{access.RoleViewer, access.RoleEditor, access.RoleOperator, access.RoleApprover, access.RoleModelSteward}

func sdfItems(parts ...string) string {
	return `{"title":"a change","items":[` + strings.Join(parts, ",") + `]}`
}

func sdfItem(kind, name, body string) string {
	return `{"kind":"` + kind + `","name":"` + name + `","body":` + body + `}`
}

// [REQ-1505] [REQ-1508] [REQ-1864]
// A source and a mapping are added, read, changed with the tag they were read with and removed through the routes of their kind, each a proposal that the policy
// approves and merges; a change that does not change the item stores nothing.
func TestSdfASourceAndAMappingAreWrittenLikeEveryOtherDefinition(t *testing.T) {
	s := sdfNew(t, true, sdfAll...)
	st, out, hdr := s.call("POST", "/v1/source-definitions", impSource("src_a", "ds_a"))
	d := kdsData(out)
	if st != 201 || d["state"] != "merged" || hdr.Get("Location") != "/v1/source-definitions/src_a" || hdr.Get("ETag") != `"r1"` {
		t.Fatalf("a new source: %d %v %v", st, out, hdr)
	}
	if st, out, _ = s.call("POST", "/v1/source-definitions", impSource("src_a", "ds_a")); st != 409 {
		t.Errorf("a source that is there: %d %v", st, out)
	}
	if st, out, _ = s.call("POST", "/v1/mapping-definitions", impMapping("src_a", impFeed("f_a", "ds_a"))); st != 201 || kdsData(out)["state"] != "merged" {
		t.Fatalf("a new mapping: %d %v", st, out)
	}
	st, out, hdr = s.call("GET", "/v1/source-definitions/src_a", "")
	item := kdsData(out)
	if st != 200 || item["name"] != "src_a" || item["etag"] != `"r1"` || hdr.Get("ETag") != `"r1"` || item["document"] == nil {
		t.Fatalf("a read: %d %v", st, out)
	}
	if st, out, _ = s.call("GET", "/v1/source-definitions", ""); st != 200 || len(out["data"].([]any)) != 1 {
		t.Errorf("the list: %d %v", st, out)
	}

	changed := strings.Replace(impSource("src_a", "ds_a"), `"adapter":"file"`, `"adapter":"file","name":"Inventory"`, 1)
	if st, out, _ = s.call("PUT", "/v1/source-definitions/src_a", changed); st != 428 {
		t.Errorf("a change without the tag: %d %v", st, out)
	}
	if st, out, _ = s.call("PUT", "/v1/source-definitions/src_a", changed, "If-Match", `"r9"`); st != 412 {
		t.Errorf("a change with a tag that is not the current one: %d %v", st, out)
	} else if _, told := out["changed_fields"]; told {
		// REQ-1864: r9 is no revision of the item, so the server cannot say what changed and says nothing (an empty list would say that nothing changed)
		t.Errorf("a tag that names no revision gets no changed_fields: %v", out)
	}
	st, out, hdr = s.call("PUT", "/v1/source-definitions/src_a", changed, "If-Match", `"r1"`)
	if st != 200 || hdr.Get("ETag") != `"r2"` || kdsData(out)["state"] != "merged" {
		t.Fatalf("a change: %d %v %v", st, out, hdr)
	}
	if st, out, _ = s.call("PUT", "/v1/source-definitions/src_a", changed, "If-Match", `"r2"`); st != 200 || kdsData(out)["state"] != "unchanged" {
		t.Errorf("the same document again: %d %v", st, out)
	}
	// taking out a mapping changes what the KG is made of (grade R3: two approvals, one an admin), so it waits for them
	if st, out, _ = s.call("DELETE", "/v1/mapping-definitions/src_a", "", "If-Match", `"r1"`); st != 202 || kdsData(out)["state"] != "in_review" {
		t.Errorf("a removal: %d %v", st, out)
	}
	if st, _, _ = s.call("GET", "/v1/mapping-definitions/src_a", ""); st != 200 {
		t.Errorf("a mapping whose removal waits: %d", st)
	}
}

// [REQ-1507] [REQ-1510]
// A check tells every problem and stores nothing; a document that holds the value of a secret is refused by every route; how a source is reached is changed only by a
// caller who holds run_sources.
func TestSdfEveryRouteMakesTheSameChecksAndAConnectionNeedsRunSources(t *testing.T) {
	s := sdfNew(t, true, sdfAll...)
	secret := strings.Replace(impSource("src_a", "ds_a"), `"adapter":"file"`, `"adapter":"http","connection":{"base_url":"https://inventory.example.test","headers":{"Authorization":"Bearer abc123"}}`, 1)
	st, out, _ := s.call("POST", "/v1/source-definitions:validate", secret)
	if d := kdsData(out); st != 200 || d["valid"] != false || len(d["problems"].([]any)) == 0 {
		t.Errorf("a check of a secret: %d %v", st, out)
	}
	if st, _, _ = s.call("POST", "/v1/source-definitions", secret); st != 422 {
		t.Errorf("a save of a secret: %d", st)
	}
	if st, _, _ = s.call("POST", "/v1/proposals", sdfItems(sdfItem("source", "src_a", secret))); st != 422 {
		t.Errorf("a proposal of a secret: %d", st)
	}
	if st, out, _ = s.call("GET", "/v1/source-definitions", ""); st != 200 || len(out["data"].([]any)) != 0 {
		t.Errorf("a check or a refusal stored: %d %v", st, out)
	}

	editor := sdfNew(t, true, access.RoleViewer, access.RoleEditor, access.RoleApprover)
	if st, out, _ = editor.call("POST", "/v1/source-definitions", impSource("src_a", "ds_a")); st != 403 || out["code"] != "permission.role_missing" {
		t.Errorf("a new source by an editor: %d %v", st, out)
	}
	if st, out, _ = editor.call("POST", "/v1/proposals", sdfItems(sdfItem("source", "src_a", impSource("src_a", "ds_a")))); st != 403 {
		t.Errorf("a new source by an editor in a proposal: %d %v", st, out)
	}
	st, out, _ = editor.call("POST", "/v1/proposals:validate", sdfItems(sdfItem("source", "src_a", impSource("src_a", "ds_a"))))
	if items := kdsData(out)["items"].([]any); st != 200 || items[0].(map[string]any)["allowed"] != false || items[0].(map[string]any)["change"] != "connection" {
		t.Errorf("the check says what the editor may not: %d %v", st, out)
	}
}

// [REQ-1506]
// Several definitions of different kinds go in one proposal, all or none, in the order of the request; the check of the whole set covers a mapping that reads a
// source of the same change; an item that exists needs its tag; the run an agent acts for is taken here only from a service account.
func TestSdfSeveralDefinitionsAreOneProposal(t *testing.T) {
	s := sdfNew(t, true, sdfAll...)
	body := sdfItems(sdfItem("source", "src_a", impSource("src_a", "ds_a")), sdfItem("mapping", "src_a", impMapping("src_a", impFeed("f_a", "ds_a"))), sdfItem("objective", "sdf-fresh", kdsObjective2))
	st, out, hdr := s.call("POST", "/v1/proposals", body)
	d := kdsData(out)
	items, _ := d["items"].([]any)
	if st != 201 || d["state"] != "merged" || len(items) != 3 || !strings.HasPrefix(hdr.Get("Location"), "/v1/proposals/") || items[2].(map[string]any)["kind"] != "objective" {
		t.Fatalf("a proposal of three: %d %v", st, out)
	}
	if st, out, _ = s.call("GET", "/v1/objectives/sdf-fresh", ""); st != 200 {
		t.Errorf("the objective of the proposal: %d %v", st, out)
	}
	// a mapping whose source is not there makes the whole change fail and nothing of it is stored
	bad := sdfItems(sdfItem("objective", "sdf-two", strings.Replace(kdsObjective2, "sdf-fresh", "sdf-two", 1)), sdfItem("mapping", "no_source", impMapping("no_source", impFeed("f_x", "ds_x"))))
	if st, out, _ = s.call("POST", "/v1/proposals", bad); st != 422 {
		t.Errorf("a mapping with no source: %d %v", st, out)
	}
	if st, _, _ = s.call("GET", "/v1/objectives/sdf-two", ""); st != 404 {
		t.Errorf("a change that failed stored an item: %d", st)
	}
	// an item that exists is changed with its tag
	again := sdfItems(sdfItem("objective", "sdf-fresh", strings.Replace(kdsObjective2, `"warning"`, `"critical"`, 1)))
	if st, out, _ = s.call("POST", "/v1/proposals", again); st != 422 {
		t.Errorf("an item that exists without its tag: %d %v", st, out)
	}
	tagged := strings.Replace(again, `"kind":"objective"`, `"kind":"objective","if_match":"\"r1\""`, 1)
	if st, out, _ = s.call("POST", "/v1/proposals", tagged); st != 201 {
		t.Errorf("an item that exists with its tag: %d %v", st, out)
	}
	stale := strings.Replace(again, `"kind":"objective"`, `"kind":"objective","if_match":"\"r1\""`, 1)
	if st, _, _ = s.call("POST", "/v1/proposals", stale); st != 412 {
		t.Errorf("a stale tag: %d", st)
	}
	if st, out, _ = s.call("POST", "/v1/proposals", `{"agent_run_id":"run-1","items":[`+sdfItem("objective", "sdf-three", strings.Replace(kdsObjective2, "sdf-fresh", "sdf-three", 1))+`]}`); st != 422 {
		t.Errorf("a person states the run of an agent: %d %v", st, out)
	}
}

const kdsObjective2 = `{"id":"sdf-fresh","target":{"kind":"feed","id":"f_a"},"kind":"freshness","threshold":{"within":"36h"},"period":"28d","allowed_miss":0.05,"severity":"warning"}`

// [REQ-1508]
// The way that skipped the review is gone, and without the policy a proposal waits for another person: 202 with the proposal in Location.
func TestSdfOnlyThePolicyShortensTheWay(t *testing.T) {
	s := sdfNew(t, false, sdfAll...)
	for _, path := range []string{"/v1/definition-items:apply", "/v1/definition-items:validate"} {
		if st, _, _ := s.call("POST", path, `{"items":[]}`); st != 404 && st != 405 {
			t.Errorf("%s still answers: %d", path, st)
		}
	}
	st, out, hdr := s.call("POST", "/v1/source-definitions", impSource("src_a", "ds_a"))
	if d := kdsData(out); st != 202 || d["state"] != "in_review" || hdr.Get("Location") != "/v1/proposals/"+d["proposal_id"].(string) {
		t.Fatalf("a source waits for the review: %d %v %v", st, out, hdr)
	}
	if st, out, _ = s.call("GET", "/v1/source-definitions", ""); st != 200 || len(out["data"].([]any)) != 0 {
		t.Errorf("a source that waits is not in the head: %d %v", st, out)
	}
}
