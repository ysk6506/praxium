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
