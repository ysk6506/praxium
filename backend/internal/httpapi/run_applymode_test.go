package httpapi_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// [REQ-1512]
// The record of a run keeps its own words for the way to the apply, and the answer gives the words of the contract.
func TestARunSaysItsWayToTheApplyInTheWordsOfTheContract(t *testing.T) {
	fake := &irReviewFake{irFake: irNewFake()}
	stored := map[int64]string{1: ingestsvc.ApplyAutomatic, 2: ingestsvc.ApplyAfterConfirmation}
	for no, mode := range stored {
		r := irRun(no, "src_inventory", "succeeded")
		r.ApplyMode = mode
		fake.irPut(r)
	}
	e := irServer(t, fake, access.RoleOperator)
	for path, want := range map[string]string{"/v1/sync-runs/R-000001": "auto", "/v1/sync-runs/R-000002": "after_review"} {
		r := e.get(path)
		e.irFits("GET", "/v1/sync-runs/{run_id}", r)
		if got := irData(t, r)["apply_mode"]; got != want {
			t.Errorf("%s: apply_mode %v, want %v", path, got, want)
		}
	}
	if fake.runs[1].ApplyMode != ingestsvc.ApplyAutomatic || fake.runs[2].ApplyMode != ingestsvc.ApplyAfterConfirmation {
		t.Errorf("the records were changed: %+v", fake.runs)
	}
}
