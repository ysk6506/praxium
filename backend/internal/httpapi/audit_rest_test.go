package httpapi_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
)

const grToken = "pxm_0123456789abcdef_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// The read of the audit record (ADR-0194 8) and what the routes write to it. Helpers of this file start with gr as they share the rig of the grants.

// [REQ-586] [REQ-212]
// The administrator and the auditor read the record, newest first, and nobody else; a line is filtered by what it is about; the answers fit the contract.
func TestAuditRecordIsReadByAdministratorsAndAuditorsOnly(t *testing.T) {
	e := grNew(t, nil)
	ctx := context.Background()
	for i, a := range []struct{ action, actor, target, outcome string }{
		{access.ActionSecretOpened, "server", "inventory_login", access.OutcomeAllowed},
		{access.ActionSecretOpened, "server", "crm_login", access.OutcomeRefused},
		{access.ActionQueryAudit, "ada", "q1", access.OutcomeOK},
	} {
		e.clock.Advance(1_000_000_000)
		if err := e.audit.Append(ctx, access.AuditEntry{Actor: a.actor, Action: a.action, TargetKind: "secret", TargetID: a.target, Outcome: a.outcome,
			Detail: map[string]any{"source_id": fmt.Sprint("src", i), "token": grToken}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, who := range []string{"viewer", "operator", "ed1", "ap1"} {
		if st, _ := e.call(who, "GET", "/v1/audit-records", "", ""); st != 403 {
			t.Fatalf("%s reads no audit record: %d", who, st)
		}
	}
	for _, who := range []string{"admin", "auditor"} {
		st, out := e.call(who, "GET", "/v1/audit-records", "/v1/audit-records", "")
		items, _ := out["data"].([]any)
		if st != 200 || len(items) != 3 {
			t.Fatalf("%s: %d %v", who, st, out)
		}
		if first := items[0].(map[string]any); first["action"] != access.ActionQueryAudit {
			t.Fatalf("the newest line is first: %v", first)
		}
	}
	st, out := e.call("auditor", "GET", "/v1/audit-records?filter[action][equals]=secret_opened&filter[target_id][equals]=inventory_login", "/v1/audit-records", "")
	if items, _ := out["data"].([]any); st != 200 || len(items) != 1 || items[0].(map[string]any)["outcome"] != access.OutcomeAllowed {
		t.Fatalf("filter: %d %v", st, out)
	}
	st, out = e.call("auditor", "GET", "/v1/audit-records?filter[outcome][in]=refused,allowed", "/v1/audit-records", "")
	if items, _ := out["data"].([]any); st != 200 || len(items) != 2 {
		t.Fatalf("in: %d %v", st, out)
	}
}

// [REQ-210] [REQ-212]
// A token or a value that a caller put in the detail of a line is not kept: the record cuts it out, and the answer never has it.
func TestAuditRecordNeverHoldsATokenOrAValue(t *testing.T) {
	e := grNew(t, nil)
	if err := e.audit.Append(context.Background(), access.AuditEntry{Actor: "ada", Action: "x", Outcome: access.OutcomeOK,
		Detail: map[string]any{"password": grValue, "note": "sent " + grToken, "nested": map[string]any{"secret": grValue}, "ok": "kept"}}); err != nil {
		t.Fatal(err)
	}
	st, out := e.call("admin", "GET", "/v1/audit-records", "/v1/audit-records", "")
	if st != 200 || strings.Contains(fmt.Sprint(out), grValue) || strings.Contains(fmt.Sprint(out), grToken) {
		t.Fatalf("the value or the token is in the answer: %d %v", st, out)
	}
	if !strings.Contains(fmt.Sprint(out), "kept") {
		t.Fatalf("the rest of the detail stays: %v", out)
	}
}

// [REQ-161]
// A grant that is given and taken back through the routes is in the record of a server whose store writes it; the routes themselves write the
// changes of the switches and the holds (the grants are written by the store, which is tested in the identity unit).
func TestTheRoutesWriteWhatTheyChangeToTheRecord(t *testing.T) {
	e := grNew(t, nil)
	e.call("operator", "POST", "/v1/query-switches", "", `{"saved_query_id":"q9","reason":"slow"}`)
	lines := e.lines(access.ActionQuerySwitched)
	if len(lines) != 1 || lines[0].Actor != "operator" || lines[0].ActorKind != "person" || lines[0].Outcome != access.OutcomeOK || lines[0].TargetID != "saved_q9" || lines[0].TraceID == "" {
		t.Fatalf("the line of a switch: %+v", lines)
	}
}
