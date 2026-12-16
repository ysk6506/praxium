package ingest

import "testing"

// [REQ-1453]
// The depth of a line of steps may not pass what a mapping holds of the ancestors of an object in its key: an object of the last step has
// at most one ancestor for each step before it, and MaxContextDepth is the most a key holds.
func TestStepsTheMostStepsAreWithinTheContextDepthOfAKey(t *testing.T) {
	if MaxSteps-1 > MaxContextDepth {
		t.Errorf("a line of %d steps gives an object %d ancestors, and a key holds %d", MaxSteps, MaxSteps-1, MaxContextDepth)
	}
}
