package contract

import (
	"slices"
	"testing"
)

// [REQ-1512]
// The way a run goes on to the apply, its kind and what started it are enumerations of the contract, each open: a client keeps a value it does not know.
func TestTheEnumerationsOfARunAreOpen(t *testing.T) {
	raw, ok := loadDoc(t).Schema("SyncRun")
	if !ok {
		t.Fatal("the contract has no SyncRun schema")
	}
	props := raw.(map[string]any)["properties"].(map[string]any)
	for name, want := range map[string][]string{
		"apply_mode": {"auto", "after_review"},
		"kind":       {"full", "incremental", "stream"},
		"trigger":    {"manual", "schedule", "push", "refresh"},
	} {
		p, _ := props[name].(map[string]any)
		values, _ := p["enum"].([]any)
		if p["x-open-enum"] != true {
			t.Errorf("%s is not an open enumeration", name)
		}
		for _, v := range want {
			if !slices.Contains(values, any(v)) {
				t.Errorf("%s lacks %s: %v", name, v, values)
			}
		}
		if name == "apply_mode" && len(values) != len(want) {
			t.Errorf("apply_mode has the words of the request of a run only: %v", values)
		}
	}
}
