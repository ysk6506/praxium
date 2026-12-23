package pgingest

import "testing"

// The waiting count of a report is the lines of the run's own source, as every number of a report is of the run's range (ADR-0259, ADR-0265): it does not depend on whether
// the run computed everything or only its own records. The data is made up.

// [REQ-2018]
func TestRpcTheWaitingOfAReportIsTheLinesOfItsOwnSourceInEveryRun(t *testing.T) {
	k := rpcWaitWorld(t)
	other := rpcLimits("M1,slurm,c9,P9,quota")
	own := rpcLimits("L1,slurm,c1,P1,quota", "L2,slurm,c1,P2,quota")
	runs := []struct {
		view  *flwServer
		texts pgiTexts
		want  int
	}{{k.vb, other, 1}, {k.va, own, 2}, {k.vb, other, 1}, {k.va, own, 2}, {k.vb, other, 1}}
	for i, r := range runs {
		if _, _, w := rpcFigures(prkRun(t, r.view, r.texts, i).Report); w != r.want {
			t.Errorf("run %d: %d waiting, want the %d lines of its own source", i+1, w, r.want)
		}
	}
}
