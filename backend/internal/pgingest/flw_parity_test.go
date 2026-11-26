package pgingest

import (
	"context"
	"testing"
	"time"
)

// The KG the runner of the new flow makes, held to the one the old pipeline makes from the same captures, and frozen (ADR-0129, decision 5
// of the design lead): a run after another (a first one, servers that change and move, a virtual machine and a rack that are not seen any
// more and then retire), the two KGs have the same state hash, the new one is what its head says, and the hashes are written below so that
// the comparison stands when the old pipeline is gone (I-7d).

// flwFrozen is the state hash of the KG after each run of dfiParitySteps: the first 16 hex digits of the sum and the rows.
var flwFrozen = []string{"ff1a6a14a635b059/11", "794aff69dfd5e8e3/11", "794aff69dfd5e8e3/11", "882aab3fdbdf1188/8", "882aab3fdbdf1188/8"}

// [REQ-992]
func TestFlwTheKGTheRunnerMakesIsTheOneTheOldPipelineMakesFromTheSameCapturesAndIsFrozen(t *testing.T) {
	o := rcpOldNew(t, rclSourceA, dfiMappingRetire)
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	retired := 0
	for n, texts := range dfiParitySteps() {
		at := rdfT0.Add(time.Duration(n) * 13 * time.Hour)
		for name, text := range texts {
			o.fetch.text[name] = text
		}
		o.clock.Set(at)
		if _, err := o.runner.Run(context.Background(), o.plan, o.kg.ID); err != nil {
			t.Fatalf("run %d: the old run: %v", n, err)
		}
		res := flwWhole(v, t, texts, at)
		retired += res.Report.Diff.RetiredObjects
		// the objects the run closes are the candidates the expansion found not retired yet, and the fourth step counts the ones retired
		// already too
		if r := res.Report; r.Diff.RetiredObjects != r.Expand.RetiringNew || r.Expand.RetiringNew > r.Recompute.RetiringAll {
			t.Errorf("run %d: %d objects retire, %d candidates of the expansion, %d of the fourth step", n, r.Diff.RetiredObjects, r.Expand.RetiringNew, r.Recompute.RetiringAll)
		}
		old, err := o.runner.Store.Head(context.Background(), o.kg.ID)
		if err != nil {
			t.Fatal(err)
		}
		got := flwHead(v, t)
		if !got.Equal(old.Hash) {
			t.Errorf("run %d: the state hash of the runner is %s and the old pipeline's %s", n, flwHashText(got), flwHashText(old.Hash))
		}
		if flwHashText(got) != flwFrozen[n] {
			t.Errorf("run %d: the state hash is %s, and %s was frozen", n, flwHashText(got), flwFrozen[n])
		}
	}
	if retired < 2 {
		t.Errorf("the runs retired %d objects", retired)
	}
}
