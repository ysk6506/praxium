package pgingestmake

import (
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"strconv"
	"strings"
	"testing"
)

// mwtWaitingFor is the report's rows by the source they wait for, as one text.
func mwtWaitingFor(r ingest.RunReport) string {
	out := ""
	for _, w := range r.WaitingFor {
		out += w.Source + " " + w.Reason + " " + strconv.Itoa(w.Count) + ";"
	}
	return out
}

// [REQ-478]
// A source that is not collected has the reason it is not (not yet ingested, disabled, held), and what waits is counted for the source it waits for with
// that reason; a reference is told by a key that names its source and its definition.
func TestMwtAWaitHasTheReasonAndTheSourceItWaitsFor(t *testing.T) {
	plans := msrPlans(t, []string{pgingestrig.RclSourceA, pgingestrig.RclSourceB}, msrWait)
	planA, planB := plans["src_rcl_a"], plans["src_rcl_b"]
	bundle, err := ingest.NewPlanBundle(map[int64]*ingest.Plan{1: planA})
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{ingest.WaitNotYetIngested, ingest.WaitSourceDisabled, ingest.WaitSourceHeld} {
		bundle.WithUncollectedBecause([]*ingest.Plan{planB}, map[string]string{"src_rcl_b": reason})
		refs := bundle.WaitingRefs()
		if len(refs) != 2 {
			t.Fatalf("the value feed and the link wait: %+v", refs)
		}
		for _, r := range refs {
			got := bundle.WaitedFor(r)
			if len(got) != 1 || got[0] != (ingest.Waited{Source: "src_rcl_b", Reason: reason}) {
				t.Errorf("%s waits for %+v, not the source for the reason %s", r.Key(), got, reason)
			}
			if back, ok := ingest.ParseWaitingKey(r.Key()); !ok || back != r {
				t.Errorf("the key %q does not give the reference back: %+v", r.Key(), back)
			}
		}
	}
	kinds, by := bundle.WaitingCounts(map[string]int{refsKey(bundle, false): 3, refsKey(bundle, true): 2}, map[string]int{refsKey(bundle, false): 4})
	if len(by) != 1 || by[0].Source != "src_rcl_b" || by[0].Count != 9 || kinds[ingest.ProblemOrphanValue] != 4 || len(kinds) != 1 {
		t.Errorf("the rows set aside and the records left unread wait for the source: %+v, and the records left are %+v", by, kinds)
	}
	if _, ok := ingest.ParseWaitingKey("x/f1"); ok {
		t.Error("a key of no source was taken")
	}
}

// refsKey is the key of the link reference (link) or the feed one of the bundle's waiting references.
func refsKey(b *ingest.PlanBundle, link bool) string {
	for _, r := range b.WaitingRefs() {
		if r.Link == link {
			return r.Key()
		}
	}
	return ""
}

// [REQ-478]
// A wait is read again only by the run that can resolve it: the run of the source that waits, whose feeds make no object of the type it needs, leaves it
// (dormant); the run of the source that makes the object does not.
func TestMwtOnlyTheRunOfASourceThatMakesTheObjectReadsAWaitAgain(t *testing.T) {
	plans := msrPlans(t, []string{pgingestrig.RclSourceA, pgingestrig.RclSourceB}, msrWait)
	planA, planB := plans["src_rcl_a"], plans["src_rcl_b"]
	bundle, err := ingest.NewPlanBundle(map[int64]*ingest.Plan{1: planA, 2: planB})
	if err != nil {
		t.Fatal(err)
	}
	if got := bundle.WithUncollected([]*ingest.Plan{planB}).DormantRefs(1); len(got) != 2 {
		t.Errorf("the run of the source that waits leaves both of its waiting references: %+v", got)
	}
	if got := bundle.DormantRefs(2); len(got) != 0 {
		t.Errorf("the run of the source that makes the racks reads what waits for them: %+v", got)
	}
	if got := bundle.WithUncollected(nil).DormantRefs(1); len(got) != 0 {
		t.Errorf("nothing waits when every source is collected: %+v", got)
	}
}

// [REQ-478] [REQ-645]
// A source that waits for a source that is not collected does not read its waiting records again in every run of its own: the identification leaves
// them unread (no record of the run for them) and the report counts them as waiting, for the source and with its reason. The run that collects the source
// reads them and resolves them.
func TestMwtAWaitThatGoesOnIsNotReadAgainByTheRunsOfOtherSourcesAndIsStillCounted(t *testing.T) {
	plans := msrPlans(t, []string{pgingestrig.RclSourceA, pgingestrig.RclSourceB}, msrWait)
	planA, planB := plans["src_rcl_a"], plans["src_rcl_b"]
	s := pgingestrig.RdfNew(t, planA)
	v := pgingestrig.FlwServerOf(s, t, "server-a", map[int64]*ingest.Plan{s.Ref.SrcNo: planA})
	v.Plans.WithUncollectedBecause([]*ingest.Plan{planB}, map[string]string{"src_rcl_b": ingest.WaitSourceDisabled})
	l, res := pgingestrig.PrkGo(v, t, msrWaitA, 0, nil)
	pgingestrig.PrkOK(t, "the first run", res)
	if got := mwtWaitingFor(res.Report); got != "src_rcl_b source_disabled 4;" {
		t.Errorf("the first run waits for %q", got)
	}
	if n := pgingestrig.GrdCounts(s, t, l.No, "identify,counts,seeded"); n != "0" {
		t.Errorf("the first run had %s starting records of references that are not solved", n)
	}
	// the same rows again: nothing changed, and the references that wait are not records of the run
	l, res = pgingestrig.PrkGo(v, t, msrWaitA, 1, nil)
	pgingestrig.PrkOK(t, "the run again", res)
	if n := pgingestrig.GrdCounts(s, t, l.No, "identify,counts,seeded"); n != "0" {
		t.Errorf("the run read %s records that wait for a source that is not collected: a wait that goes on makes every run read all of them again", n)
	}
	r := res.Report
	if msrCount(r.Waiting, ingest.ProblemOrphanValue) != 2 || msrCount(r.Waiting, ingest.ProblemLinkTarget) != 2 || mwtWaitingFor(r) != "src_rcl_b source_disabled 4;" ||
		len(r.WaitingSources) != 1 || r.WaitingSources[0] != "src_rcl_b" {
		t.Errorf("the run that left them says %+v for %v (%q)", r.Waiting, r.WaitingSources, mwtWaitingFor(r))
	}
	if msrProblemRows(s, t, ingest.ProblemLinkTarget, ingest.ProblemOrphanValue, ingest.ProblemContextParent) != 0 {
		t.Error("what waits became a problem")
	}
	// the source is collected: its run reads what waits for it, and the wait is over
	ref := s.E.Attach(t, s.Kg, planB)
	b := &pgingestrig.RdfSetup{E: s.E, Kg: s.Kg, Plan: planB, Ref: ref}
	both := map[int64]*ingest.Plan{s.Ref.SrcNo: planA, ref.SrcNo: planB}
	vb := pgingestrig.FlwServerOf(b, t, "server-b", both)
	res = pgingestrig.PrkRun(t, vb, msrWaitB, 2)
	pgingestrig.PrkOK(t, "the second source", res)
	if links := strings.Count("\n"+pgingestrig.GrdContent(s, t), "\nl "); links != 2 {
		t.Errorf("the run that collects the second source made %d links", links)
	}
}
