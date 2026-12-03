package pgingest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The candidates for retirement the expansion finds, held to the objects the old pipeline retired from the same captures
// (TestExpTheCandidatesForRetirement…, and the series of expParity: TestExpAnObjectThatOnlyARecordOfAFeedThatAddsValues…,
// TestExpAnObjectTwoFeedsMake…, TestExpAnObjectIsRetiredAsTheOldPipelineRetiresItWhenTheRecordOfAFeed…; ADR-0118, ADR-0121), frozen.

// frzExpLine is what a step is held by: the objects that are kept and the ones the run retires.
func frzExpLine(kept, retired int) string { return fmt.Sprintf("kept=%d retired=%d", kept, retired) }

// frzExpCandidatesFrozen is, after each step of idnMoreSteps with the feeds that retire, the digest of the ids of the objects the old
// pipeline kept and the number it retired in the step.
var frzExpCandidatesFrozen = []string{"e468c202c0d50aaf/4 kept=4 retired=0", "1e3eeeb369f7c9ed/5 kept=5 retired=0", "1e3eeeb369f7c9ed/5 kept=5 retired=0",
	"1e3eeeb369f7c9ed/5 kept=5 retired=0", "1e3eeeb369f7c9ed/5 kept=5 retired=0", "55aa9f9c10968a2d/4 kept=4 retired=1", "1e3eeeb369f7c9ed/5 kept=5 retired=0"}

// [REQ-891] [REQ-897] [REQ-997]
func TestFrzExpTheCandidatesForRetirementAreTheObjectsTheOldPipelineRetiredInTheSameCapturesAsFrozen(t *testing.T) {
	steps := idnMoreSteps()
	if len(frzExpCandidatesFrozen) != len(steps) {
		t.Fatalf("%d steps are frozen for %d steps", len(frzExpCandidatesFrozen), len(steps))
	}
	mapping := strings.ReplaceAll(idnMoreMapping, `"creates_objects":true,`, `"creates_objects":true,"retires_objects":true,`)
	s := rdfNew(t, pgiPlan(t, idnMoreSource, mapping))
	retired := 0
	for n, st := range steps {
		kept, counts := frzExpCandidateStep(s, t, n, st)
		retired += counts.Retiring
		if got := frzDigest(kept) + " " + frzExpLine(len(kept), counts.Retiring); got != frzExpCandidatesFrozen[n] {
			t.Errorf("step %d: the objects kept and the candidates are %s (%v), the old pipeline %s", n, got, kept, frzExpCandidatesFrozen[n])
		}
	}
	// the captures retire an object, and it is shown again (the object is the one it was)
	if retired == 0 {
		t.Error("the case retires nothing")
	}
}

// frzExpCandidateStep runs a step of the identification and the expansion and gives the objects that are kept and the counts.
func frzExpCandidateStep(s *rdfSetup, t *testing.T, n int, st idnMoreStep) ([]string, ingest.ExpandCounts) {
	t.Helper()
	at := rdfT0.Add(time.Duration(n) * 13 * time.Hour)
	l, _ := idnPipeline(s, t, pgiTexts{"ds_a": idnMoreTexts(st.a, true), "ds_b": idnMoreTexts(st.b, false)}, at, 0)
	counts, err := ingest.RunExpand(s.e.ctx, s.e.st, l, ingest.ExpandStart{Cards: s.plan.ExpandCards(), Feeds: expFeeds(s)})
	if err != nil {
		t.Fatal(err)
	}
	expApply(s, t)
	s.rdfSettle(t, l)
	return expList(s.e, t, fmt.Sprintf(`SELECT ref FROM "s_%d".object WHERE retired_seq IS NULL ORDER BY ref`, s.ref.KGNo)), counts
}

// frzExpSeries runs a series of runs (13 hours apart) on the new flow (the identification, the expansion, and the apply that
// expApplyMarked stands for), as expParity did, and holds each step to what the old pipeline did, frozen: the number of objects kept and
// the number retired. The old pipeline must have retired some.
func frzExpSeries(t *testing.T, source, mapping string, steps []expStep, frozen []string) {
	t.Helper()
	if len(frozen) != len(steps) {
		t.Fatalf("%d steps are frozen for %d steps", len(frozen), len(steps))
	}
	s := rdfNew(t, pgiPlan(t, source, mapping))
	retiredOld, retiredNew := 0, 0
	for n, st := range steps {
		kept, counts := frzExpSeriesStep(s, t, n, st)
		if got := frzExpLine(len(kept), counts.Retiring); got != frozen[n] {
			t.Errorf("step %d: %s; the old pipeline %s", n, got, frozen[n])
		}
		var k, r int
		_, _ = fmt.Sscanf(frozen[n], "kept=%d retired=%d", &k, &r)
		retiredOld, retiredNew = retiredOld+r, retiredNew+counts.Retiring
	}
	if retiredOld == 0 || retiredNew != retiredOld {
		t.Errorf("the old pipeline retired %d objects in all (the case has to retire some), the expansion found %d", retiredOld, retiredNew)
	}
}

// frzExpSeriesStep runs one step of a series.
func frzExpSeriesStep(s *rdfSetup, t *testing.T, n int, st expStep) ([]string, ingest.ExpandCounts) {
	t.Helper()
	at := rdfT0.Add(time.Duration(n) * 13 * time.Hour)
	texts := pgiTexts{}
	for ds, text := range st {
		texts[ds] = text
	}
	l, _ := idnPipeline(s, t, texts, at, 0)
	counts, err := ingest.RunExpand(s.e.ctx, s.e.st, l, ingest.ExpandStart{Cards: s.plan.ExpandCards(), Feeds: expFeeds(s)})
	if err != nil {
		t.Fatal(err)
	}
	expApplyMarked(s, t)
	s.rdfSettle(t, l)
	return expList(s.e, t, fmt.Sprintf(`SELECT ref FROM "s_%d".object WHERE retired_seq IS NULL ORDER BY ref`, s.ref.KGNo)), counts
}

// frzExpValueSteps is the series of TestExpAnObjectThatOnlyARecordOfAFeedThatAddsValuesStandsUnder…: the server B leaves the feed that
// makes it, and the feed that only adds values still has a row of it, to the end.
func frzExpValueSteps() []expStep {
	a3 := []string{"A,sn1,Zorvane", "B,sn2,Zorvane", "C,sn3,Zorvane"}
	without := []string{"A,sn1,Zorvane", "C,sn3,Zorvane"}
	v3 := []string{"vA,sn1,Zorvane,va", "vB,sn2,Zorvane,vb", "vC,sn3,Zorvane,vc"}
	steps := []expStep{{"ds_a": expA(a3...), "ds_v": expV(v3...)}, {"ds_a": expA(a3...), "ds_v": expV(v3...)}}
	for i := 0; i < 5; i++ {
		steps = append(steps, expStep{"ds_a": expA(without...), "ds_v": expV(v3...)})
	}
	return steps
}

// frzExpChangingSteps is the series of TestExpAnObjectIsRetiredAsTheOldPipelineRetiresItWhenTheRecordOfAFeedThatAddsValuesChanges…: the
// column the feed that only adds values reads changes in every run, and B leaves the feed that makes it for good.
func frzExpChangingSteps() []expStep {
	a3 := []string{"A,sn1,Zorvane", "B,sn2,Zorvane", "C,sn3,Zorvane"}
	without := []string{"A,sn1,Zorvane", "C,sn3,Zorvane"}
	v := func(n int) string {
		return expV(fmt.Sprintf("vA,sn1,Zorvane,va%d", n), fmt.Sprintf("vB,sn2,Zorvane,vb%d", n), fmt.Sprintf("vC,sn3,Zorvane,vc%d", n))
	}
	steps := []expStep{{"ds_a": expA(a3...), "ds_v": v(0)}, {"ds_a": expA(a3...), "ds_v": v(1)}}
	for i := 0; i < 6; i++ {
		steps = append(steps, expStep{"ds_a": expA(without...), "ds_v": v(i + 2)})
	}
	return steps
}

// The frozen steps of the series.
var (
	frzExpValueFrozen = []string{"kept=3 retired=0", "kept=3 retired=0", "kept=3 retired=0", "kept=3 retired=0", "kept=2 retired=1", "kept=2 retired=0",
		"kept=2 retired=0"}
	frzExpTwoFirstFrozen = []string{"kept=2 retired=0", "kept=2 retired=0", "kept=2 retired=0", "kept=2 retired=0", "kept=2 retired=0", "kept=2 retired=0",
		"kept=2 retired=0", "kept=2 retired=0", "kept=2 retired=0", "kept=1 retired=1", "kept=1 retired=0", "kept=1 retired=0"}
	frzExpTwoLastFrozen = []string{"kept=2 retired=0", "kept=2 retired=0", "kept=2 retired=0", "kept=2 retired=0", "kept=2 retired=0", "kept=2 retired=0",
		"kept=2 retired=0", "kept=2 retired=0", "kept=2 retired=0", "kept=1 retired=1", "kept=1 retired=0", "kept=1 retired=0"}
	frzExpChangingFrozen = []string{"kept=3 retired=0", "kept=3 retired=0", "kept=3 retired=0", "kept=3 retired=0", "kept=2 retired=1", "kept=2 retired=0",
		"kept=2 retired=0", "kept=2 retired=0"}
)

// [REQ-892] [REQ-897] [REQ-950] [REQ-997]
func TestFrzExpAnObjectThatOnlyARecordOfAFeedThatAddsValuesStandsUnderIsRetiredAsTheOldPipelineRetiredItAsFrozen(t *testing.T) {
	frzExpSeries(t, expValueSource, expValueMapping, frzExpValueSteps(), frzExpValueFrozen)
}

// [REQ-892] [REQ-897] [REQ-951] [REQ-997]
func TestFrzExpAnObjectTwoFeedsMakeOfWhichOneRetiresIsRetiredAsTheOldPipelineRetiredItWhicheverFeedLetsGoFirstAsFrozen(t *testing.T) {
	pgiParallel(t) // each case runs on a database of its own (ADR-0159)
	t.Run("the feed that retires lets go first", func(t *testing.T) { frzExpSeries(t, expTwoSource, expTwoMapping, expTwoSteps(0), frzExpTwoFirstFrozen) })
	t.Run("the feed that retires lets go last", func(t *testing.T) { frzExpSeries(t, expTwoSource, expTwoMapping, expTwoSteps(1), frzExpTwoLastFrozen) })
}

// [REQ-892] [REQ-897] [REQ-980] [REQ-997]
func TestFrzExpAnObjectIsRetiredAsTheOldPipelineRetiredItWhenTheRecordOfAFeedThatAddsValuesChangesInEveryRunAsFrozen(t *testing.T) {
	frzExpSeries(t, expValueSource, expValueMapping, frzExpChangingSteps(), frzExpChangingFrozen)
}
