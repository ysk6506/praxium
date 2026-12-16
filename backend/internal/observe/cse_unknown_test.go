package observe

import "testing"

// [REQ-1428]
func TestAnUnknownResourceSaysWhyNothingWasMeasuredAndAnyOtherSaysNothing(t *testing.T) {
	unknown := Health{Kind: ResSource, ID: "src_a", State: Unknown, Own: Unknown}.View()
	if unknown["unknown_reason"] != UnknownReason {
		t.Errorf("an unknown resource gives %v", unknown["unknown_reason"])
	}
	if _, has := (Health{Kind: ResSource, ID: "src_a", State: Healthy, Own: Healthy}).View()["unknown_reason"]; has {
		t.Error("a healthy resource gives a reason that it is unknown")
	}
}
