package pgingest

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// What the unresolved count of a report keeps to the waiting count (ADR-0264 decision 2). A line that is left with no object because its parent is made by a source the KG has
// not collected yet is not a problem: the run sets it aside and counts it as waiting. So, for the run's own source, the unresolved lines are the lines of its problems that leave a
// line with no object (context_parent_missing among them) and the lines of the run that went to waiting. The lines a run does not read again (the wait goes on and the run cannot
// resolve it) are in waiting and not in unresolved, and waiting counts the lines of every source of the KG. Every helper starts with rpc. The data is made up.

// rpcLimitsOnly is a source of limits whose schedulers and projects only another source makes.
const rpcLimitsOnly = `{"id":"src_rpc1","name":"rpc1","adapter":"file","datasets":[` +
	`{"id":"ds_limits","parser":"csv","natural_key":["row_id"],"columns":[{"name":"row_id"},{"name":"fam"},{"name":"cluster"},{"name":"project"},{"name":"kind"}]}]}`

var rpcLimitsMapping = `{"feeds":[` + `{"id":"f_limit","dataset":"ds_limits","object_type":"UsageLimit","creates_objects":true,"basis":"declared",` +
	`"attributes":[{"attribute":"name","column":"row_id"},{"attribute":"limit_kind","column":"kind"}],"identity":[` + mckLimitKey + `]}` + `]}`

func rpcLimits(rows ...string) pgiTexts {
	return pgiTexts{"ds_limits": "row_id,fam,cluster,project,kind\n" + strings.Join(append(append([]string{}, rows...), ""), "\n")}
}

// rpcWaitWorld is a KG with two sources of limits, whose schedulers and projects a third source makes, which the KG has not collected yet.
func rpcWaitWorld(t *testing.T) prkKG {
	t.Helper()
	planA := pgiPlan(t, rpcLimitsOnly, rpcLimitsMapping)
	planB := pgiPlan(t, strings.ReplaceAll(rpcLimitsOnly, "src_rpc1", "src_rpc3"), rpcLimitsMapping)
	planP := pgiPlan(t, strings.ReplaceAll(mckSource, "src_mck", "src_rpc2"), mckMapping)
	k := prkNew(t, planA, planB, false)
	k.va.plans.WithUncollected([]*ingest.Plan{planP})
	k.vb.plans.WithUncollected([]*ingest.Plan{planP})
	return k
}

// rpcFigures are what a report says of the lines that wait for a parent: its unresolved, its problems of context_parent_missing and its waiting of the same code.
func rpcFigures(r ingest.RunReport) (unresolved, problems, waiting int) {
	return r.Identify.Unresolved, rpcCount(r.Problems, ingest.ProblemContextParent), rpcCount(r.Waiting, ingest.ProblemContextParent)
}

// A line that waits for a parent a source that is not collected makes is no problem, and it is counted once: as one of the unresolved lines of its own source and as one of the
// waiting. A source that reads it again in every run (a complete capture reads again what has no object) does not count it twice as waiting.
//
// [REQ-1997]
func TestRpcALineThatWaitsForAParentIsCountedOnceAsUnresolvedAndAsWaitingAndNotAsAProblem(t *testing.T) {
	k := rpcWaitWorld(t)
	first := prkRun(t, k.va, rpcLimits("L1,slurm,c1,P1,quota", "L2,slurm,c1,P2,quota"), 0).Report
	if n, p, w := rpcFigures(first); n != 2 || p != 0 || w != 2 {
		t.Fatalf("the first run: %d unresolved, %d problems, %d waiting; want 2, 0 and 2 (%+v)", n, p, w, first.Waiting)
	}
	// the same two lines and a third: the two are read again as the lines that have no object are, and the report says three, not five
	second := prkRun(t, k.va, rpcLimits("L1,slurm,c1,P1,quota", "L2,slurm,c1,P2,quota", "L3,slurm,c1,P3,quota"), 1).Report
	if n, p, w := rpcFigures(second); n != 3 || p != 0 || w != 3 {
		t.Errorf("the second run: %d unresolved, %d problems, %d waiting; want 3, 0 and 3 (%+v)", n, p, w, second.Waiting)
	}
}

// What waits is counted for the whole KG and what is unresolved for the source of the run: the lines of another source that wait for the same source are waiting in the report of a
// run that does not read them, and they are not its unresolved lines. So the unresolved lines of a source are its problems of the code (none here) and its own lines that went to
// waiting, and the waiting count is that and the lines of the other sources that the run left unread.
//
// [REQ-1997]
func TestRpcTheWaitingOfAReportCountsTheLinesOfOtherSourcesThatItsUnresolvedDoesNotCount(t *testing.T) {
	k := rpcWaitWorld(t)
	other := prkRun(t, k.vb, rpcLimits("M1,slurm,c9,P9,quota"), 0).Report
	if n, p, w := rpcFigures(other); n != 1 || p != 0 || w != 1 {
		t.Fatalf("the other source: %d unresolved, %d problems, %d waiting; want 1, 0 and 1", n, p, w)
	}
	r := prkRun(t, k.va, rpcLimits("L1,slurm,c1,P1,quota"), 1).Report
	n, p, w := rpcFigures(r)
	if n != 1 || p != 0 || w != 2 {
		t.Errorf("the run of the first source: %d unresolved, %d problems, %d waiting; want 1, 0 and 2 (its own line and the line of the other source)", n, p, w)
	}
	if got := n - p; got != 1 {
		t.Errorf("the own lines that went to waiting are %d, wanted 1", got)
	}
	// the same again: nothing grows
	r = prkRun(t, k.va, rpcLimits("L1,slurm,c1,P1,quota"), 2).Report
	if n, p, w := rpcFigures(r); n != 1 || p != 0 || w != 2 {
		t.Errorf("the run of the first source again: %d unresolved, %d problems, %d waiting; want 1, 0 and 2", n, p, w)
	}
}
