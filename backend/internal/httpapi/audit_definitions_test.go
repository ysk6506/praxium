package httpapi_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-164] [REQ-1680] [REQ-1681]
// The auditor of the definitions turns what the service tells into lines of the audit record: who, the set and how it came to be, the items with their
// kind and the names of the fields that changed, and no value; an export is a line of its own.
func TestAudDefinitionsAuditorWritesTheChangeAndTheExport(t *testing.T) {
	log := access.NewMemoryAuditLog(0, nil)
	a := httpapi.DefinitionsAuditor{Log: log, Logger: slog.New(slog.DiscardHandler)}
	at := irStart
	a.Changed(context.Background(), definitions.ChangeRecord{At: at, Actor: definitions.Actor{ID: "ada", Kind: definitions.ActorAgent, OnBehalfOf: "bo", RunID: "run-1"},
		SetNo: 4, ParentSetNo: 3, Origin: definitions.OriginRestore, ProposalID: "prop-1", Omitted: 2,
		Items: []definitions.ItemChange{{ItemID: "item-1", Kind: "source", Name: "src_a", Op: definitions.OpChanged, Revision: 2, Keys: []string{"connection.port", "token"}}}})
	a.Exported(context.Background(), definitions.ExportRecord{At: at, Actor: definitions.Actor{ID: "ada"}, SetNo: 4,
		Items: []definitions.ExportedItem{{ItemID: "item-1", Kind: "source", Name: "src_a", Revision: 2}}})
	lines, err := log.Query(context.Background(), access.AuditQuery{ActionPrefix: "definition_"})
	if err != nil || len(lines) != 2 {
		t.Fatalf("lines: %v %v", lines, err)
	}
	exp, chg := lines[0], lines[1]
	if chg.Action != access.ActionDefinitionChanged || chg.Actor != "ada" || chg.ActorKind != string(access.SubjectSystemAccount) || chg.TargetKind != "definition_set" ||
		chg.TargetID != "4" || chg.Outcome != access.OutcomeOK || chg.Detail["origin"] != "restore" || chg.Detail["proposal_id"] != "prop-1" ||
		chg.Detail["on_behalf_of"] != "bo" || chg.Detail["agent_run_id"] != "run-1" || chg.Detail["omitted_items"] != 2 {
		t.Fatalf("the change: %+v", chg)
	}
	item := chg.Detail["items"].([]any)[0].(map[string]any)
	if item["kind"] != "source" || item["op"] != "changed" || item["id"] != "item-1" || len(item["changed_keys"].([]string)) != 2 {
		t.Errorf("the item: %v", item)
	}
	if exp.Action != access.ActionDefinitionExported || exp.ActorKind != string(access.SubjectPerson) || exp.TargetID != "4" {
		t.Fatalf("the export: %+v", exp)
	}
	text, _ := json.Marshal(lines)
	if strings.Contains(string(text), "[removed]") {
		t.Errorf("a field of the detail was cut as a secret: %s", text)
	}
}

// [REQ-164] [REQ-1681]
// Reading the document of an item is an export: the line names the item and the revision and holds no part of the document.
func TestAudTheDocumentOfAnItemIsHandedOutAndAuditedWithoutItsContent(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	log := access.NewMemoryAuditLog(0, nil)
	fake := diNewFake()
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: []access.Role{access.RoleViewer}},
		DefinitionItems: fake, Audit: log, Clock: kernel.NewManualClock(irStart), IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.DiscardHandler), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	h := &harness{t: t, server: srv, handler: srv.Handler()}
	if r := h.get("/v1/definition-items/item-0000000000000001"); r.status != 200 {
		t.Fatalf("the read: %d %s", r.status, r.body)
	}
	lines, _ := log.Query(context.Background(), access.AuditQuery{Action: access.ActionDefinitionExported})
	if len(lines) != 1 || lines[0].Actor != "test-user" || lines[0].TargetID != "13" {
		t.Fatalf("the lines: %+v", lines)
	}
	item := lines[0].Detail["items"].([]any)[0].(map[string]any)
	if item["id"] != "item-0000000000000001" || item["revision"] != int64(3) || item["name"] != "src_inventory" {
		t.Errorf("the item: %v", item)
	}
	if text, _ := json.Marshal(lines); strings.Contains(string(text), "adapter") {
		t.Errorf("the document is in the line: %s", text)
	}
}
