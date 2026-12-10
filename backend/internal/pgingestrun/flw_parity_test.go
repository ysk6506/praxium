package pgingestrun

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
	"time"
)

// flwFrozen is the state hash of the KG after each run of dfiParitySteps: the first 16 hex digits of the sum and the rows.
var flwFrozen = []string{"ff1a6a14a635b059/11", "794aff69dfd5e8e3/11", "794aff69dfd5e8e3/11", "882aab3fdbdf1188/8", "882aab3fdbdf1188/8"}

// [REQ-992]
func TestFlwTheKGTheRunnerMakesIsTheOneTheOldPipelineMakesFromTheSameCapturesAndIsFrozen(t *testing.T) {
	o := pgingestrig.RcpOldNew(t, pgingestrig.RclSourceA, dfiMappingRetire)
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	retired := 0
	for n, texts := range dfiParitySteps() {
		at := pgingestrig.RdfT0.Add(time.Duration(n) * 13 * time.Hour)
		for name, text := range texts {
			o.Fetch.Text[name] = text
		}
		o.Clock.Set(at)
		if _, err := o.Runner.Run(context.Background(), o.Plan, o.Kg.ID); err != nil {
			t.Fatalf("run %d: the old run: %v", n, err)
		}
		res := pgingestrig.FlwWhole(v, t, texts, at)
		retired += res.Report.Diff.RetiredObjects
		// the objects the run closes are the candidates the expansion found not retired yet, and the fourth step counts the ones retired
		// already too
		if r := res.Report; r.Diff.RetiredObjects != r.Expand.RetiringNew || r.Expand.RetiringNew > r.Recompute.RetiringAll {
			t.Errorf("run %d: %d objects retire, %d candidates of the expansion, %d of the fourth step", n, r.Diff.RetiredObjects, r.Expand.RetiringNew, r.Recompute.RetiringAll)
		}
		old, err := o.Runner.Store.Head(context.Background(), o.Kg.ID)
		if err != nil {
			t.Fatal(err)
		}
		got := pgingestrig.FlwHead(v, t)
		if !got.Equal(old.Hash) {
			t.Errorf("run %d: the state hash of the runner is %s and the old pipeline's %s", n, pgingestrig.FlwHashText(got), pgingestrig.FlwHashText(old.Hash))
		}
		if pgingestrig.FlwHashText(got) != flwFrozen[n] {
			t.Errorf("run %d: the state hash is %s, and %s was frozen", n, pgingestrig.FlwHashText(got), flwFrozen[n])
		}
	}
	if retired < 2 {
		t.Errorf("the runs retired %d objects", retired)
	}
}
