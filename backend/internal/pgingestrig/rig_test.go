package pgingestrig

import "testing"

func TestTheSampleSourceAndMappingOfTheTestsCompileToAPlanOfThreeDatasets(t *testing.T) {
	plan := PgiPlan(t, PgiSourceJSON, PgiMappingJSON)
	if got := len(PgiDatasets(plan)); got != 3 {
		t.Fatalf("datasets: %d", got)
	}
	if len(PgiAll()) != 3 {
		t.Fatalf("texts: %d", len(PgiAll()))
	}
}
