package main

import (
	"context"
	"os"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// [REQ-1514] [REQ-1601]
func TestATrialHashesAsARunOfTheKGDoesAndGivesTheKGNoGenerationAndMakesNoKeyFile(t *testing.T) {
	ctx := context.Background()
	// a KG of the second generation: the trial hashes with the key of the installation, as a run does
	r := newHKRig(t, 40)
	if _, err := r.keys.load(ctx, true); err != nil {
		t.Fatal(err)
	}
	r.keeper.state[r.kg] = graph.HashKeyState{Gen: graph.HashKeyInstall}
	run, err := r.keys.For(ctx, r.kg)
	if err != nil {
		t.Fatal(err)
	}
	trial, err := r.keys.ForTrial(ctx, r.kg)
	if err != nil || hashOf(t, trial, r.kg, "value") != hashOf(t, run, r.kg, "value") {
		t.Errorf("a trial of a KG of the second generation hashes otherwise than a run does: %v", err)
	}
	// a new KG and a KG with rows of the first generation: nothing is written, whatever the key
	for _, applied := range []int64{0, 17} {
		n := newHKRig(t, applied)
		p, err := n.keys.ForTrial(ctx, n.kg)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := n.keeper.state[n.kg]; ok {
			t.Errorf("a trial gave a generation to a KG with %d applied", applied)
		}
		if _, err := os.Stat(n.file()); err == nil {
			t.Errorf("a trial made the key file")
		}
		if hashOf(t, p, n.kg, "value") != hashOf(t, graph.NewLegacyKeyProvider(), n.kg, "value") {
			t.Errorf("a trial of a KG of the first generation hashes with another key")
		}
	}
}
