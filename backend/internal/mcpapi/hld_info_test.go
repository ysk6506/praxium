package mcpapi

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// [REQ-793]
// kg_whoami tells the model the server holds at the moment of the call (ADR-0152): a server whose model changes while it runs gives the
// function, and the next call shows the new hash. Without the function the fixed Info is told.
func TestHldWhoamiTellsTheModelTheServerHoldsAtTheCall(t *testing.T) {
	hash := "aaaa"
	deps := ToolDeps{Info: Info{Name: "praxium", ModelHash: "fixed"}, InfoNow: func() Info {
		return Info{Name: "praxium", Version: "v", ModelVersion: "1", ModelHash: hash}
	}}
	tool := WhoamiTool(deps)
	call := Call{Subject: access.Subject{ID: "sa-1", Kind: access.SubjectSystemAccount, Roles: []access.Role{access.RoleViewer}}, Name: "kg_whoami"}
	told := func(tool Tool) string {
		t.Helper()
		res := tool.Run(context.Background(), call)
		ans, ok := res.Structured.(whoamiAnswer)
		if !ok || res.Problem != nil {
			t.Fatalf("kg_whoami: %+v", res)
		}
		return ans.Data.Model.Hash
	}
	if got := told(tool); got != "aaaa" {
		t.Fatalf("the model told: %s", got)
	}
	hash = "bbbb"
	if got := told(tool); got != "bbbb" {
		t.Fatalf("the model told after the server took another: %s", got)
	}
	deps.InfoNow = nil
	if got := told(WhoamiTool(deps)); got != "fixed" {
		t.Fatalf("without the function: %s", got)
	}
}
