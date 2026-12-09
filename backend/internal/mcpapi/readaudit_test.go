package mcpapi

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// [REQ-514] [REQ-586]
// Each read of a tool is a line of the audit record as well as of the log: who and which token, the tool, the KG, the types and the count, the version that
// answered, and no value of a filter or an attribute; a refused call is a line too.
func TestEachReadIsALineOfTheAuditRecord(t *testing.T) {
	w := newReadWorld(t)
	audit := access.NewMemoryAuditLog(0, nil)
	rg := readRig(t, w, func(c *Config) { c.Audit = audit })
	callTool(t, rg, "kg_find", map[string]any{"object_type": "Rack", "limit": 2})
	callTool(t, rg, "kg_find", map[string]any{"object_type": "NoSuchType"})
	lines, err := audit.Query(context.Background(), access.AuditQuery{Action: access.ActionMCPRead})
	if err != nil || len(lines) != 2 {
		t.Fatalf("two reads, two lines: %d %v", len(lines), err)
	}
	refused, ok := lines[0], lines[1]
	if ok.Outcome != access.OutcomeOK || ok.Actor != "agent-1" || ok.ActorKind != string(access.SubjectSystemAccount) || ok.TargetKind != "tool" || ok.TargetID != "kg_find" {
		t.Fatalf("the line of a read: %+v", ok)
	}
	if ok.Detail["token_id"] != "tok_service" || ok.Detail["result_count"] != 2 || ok.Detail["truncated"] != true || ok.TraceID == "" {
		t.Fatalf("the detail of a read: %+v", ok.Detail)
	}
	if _, has := ok.Detail["masked_attributes"]; !has || ok.Detail["generation"] == nil {
		t.Fatalf("the version and the masking are kept: %+v", ok.Detail)
	}
	if refused.Outcome != access.OutcomeRefused || refused.Detail["code"] == "ok" {
		t.Fatalf("a refused call is a line: %+v", refused)
	}
	if strings.Contains(fmt.Sprint(lines), "serial") {
		t.Errorf("no value of an attribute: %+v", lines)
	}
}

// [REQ-502]
// The masked attributes of an answer are counted, wherever they are in it.
func TestTheMaskedAttributesOfAnAnswerAreCounted(t *testing.T) {
	gen, seq, masked := inspectResult(map[string]any{
		"meta": map[string]any{"generation": float64(3), "change_seq": float64(41)},
		"data": map[string]any{"items": []any{
			map[string]any{"attributes": map[string]any{"a": map[string]any{"masked": true}, "b": map[string]any{"value": 1}}},
			map[string]any{"attributes": map[string]any{"c": map[string]any{"masked": true}}},
		}},
	})
	if gen != 3 || seq != 41 || masked != 2 {
		t.Fatalf("%d %d %d", gen, seq, masked)
	}
	if g, s, m := inspectResult(nil); g != 0 || s != 0 || m != 0 {
		t.Fatalf("nothing: %d %d %d", g, s, m)
	}
}

// [REQ-186] [REQ-189]
// The line of a read says which types and which attributes the call read (names of the model), so that the history of who reads what can be made from the
// record: a find that names an attribute, a get that gives the values back. A refused call read nothing.
func TestTheLineOfAReadSaysWhatWasRead(t *testing.T) {
	w := newReadWorld(t)
	audit := access.NewMemoryAuditLog(0, nil)
	rg := readRig(t, w, func(c *Config) { c.Audit = audit })
	sc, _, _ := callTool(t, rg, "kg_find", map[string]any{"object_type": "PhysicalServer", "attributes": []any{map[string]any{"name": "model", "op": "equals", "values": []any{"M1"}}}, "limit": 1})
	items := sc["data"].(map[string]any)["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("no server: %v", sc)
	}
	callTool(t, rg, "kg_get", map[string]any{"object_id": items[0].(map[string]any)["object_id"]})
	callTool(t, rg, "kg_find", map[string]any{"object_type": "NoSuchType"})
	lines, _ := audit.Query(context.Background(), access.AuditQuery{Action: access.ActionMCPRead})
	if len(lines) != 3 {
		t.Fatalf("three calls, three lines: %d", len(lines))
	}
	refused, get, find := lines[0], lines[1], lines[2]
	if _, has := refused.Detail[access.ReadsKey]; has {
		t.Errorf("a refused call read nothing: %+v", refused.Detail)
	}
	fr := access.ParseReads(find.Detail)
	if len(fr) != 1 || fr[0].Type != "PhysicalServer" || strings.Join(fr[0].Attributes, ",") != "model" {
		t.Errorf("the find: %+v", fr)
	}
	if gr := access.ParseReads(get.Detail); len(gr) != 1 || gr[0].Type != "PhysicalServer" || len(gr[0].Attributes) == 0 {
		t.Errorf("the get: %+v", gr)
	}
	if strings.Contains(fmt.Sprint(lines), "M1") {
		t.Errorf("no value of a condition or of an attribute: %+v", lines)
	}
}
