package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// A run says why it waits for a person when it was started to apply by itself (ADR-0252). Every helper starts with rsn.

// [REQ-1844] The run of a source whose first run is held says so with a code and a sentence; a run that waits because the caller asked for it, and a run that was
// applied, have no reason.
func TestRsnARunSaysWhyItWaitsForAPerson(t *testing.T) {
	fake := &irReviewFake{irFake: irNewFake()}
	held := irRun(5, "src_inventory", "awaiting_confirmation")
	held.ApplyMode, held.ApplyReason = "after_confirmation", ingestsvc.ApplyReasonFirstRun
	fake.irPut(held)
	asked := irRun(6, "src_inventory", "awaiting_confirmation")
	asked.ApplyMode = "after_confirmation"
	fake.irPut(asked)
	fake.irPut(irRun(7, "src_inventory", "succeeded"))
	e := irServer(t, fake, access.RoleOperator)
	for no, code := range map[string]string{"5": ingestsvc.ApplyReasonFirstRun, "6": "", "7": ""} {
		r := e.get("/v1/sync-runs/R-00000" + no)
		e.irFits("GET", "/v1/sync-runs/{run_id}", r)
		data := irData(t, r)
		reason, _ := data["apply_mode_reason"].(map[string]any)
		if r.status != http.StatusOK {
			t.Fatalf("run %s: %d %s", no, r.status, r.body)
		}
		if code == "" && data["apply_mode_reason"] != nil {
			t.Errorf("run %s has no reason: %v", no, data["apply_mode_reason"])
		}
		if code != "" && (reason["code"] != code || reason["message"] == "") {
			t.Errorf("run %s says why: %v", no, data["apply_mode_reason"])
		}
	}
}
