package ingest

import "testing"

// [REQ-713]
// A page of a list of runs holds the limit asked when it is between one and the most, and the most otherwise.
func TestRrdAPageOfRunsHoldsTheLimitAskedOrTheMost(t *testing.T) {
	for limit, want := range map[int]int{0: MaxRunListLimit, -3: MaxRunListLimit, 1: 1, 25: 25, MaxRunListLimit: MaxRunListLimit, MaxRunListLimit + 1: MaxRunListLimit} {
		if got := (RunFilter{Limit: limit}).PageLimit(); got != want {
			t.Errorf("a limit of %d holds %d, not %d", limit, got, want)
		}
	}
}
