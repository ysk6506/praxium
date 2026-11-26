package pgingest

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// flwLatest is what readers see of the power state of the servers of the KG, a volatile value: each server's id and its value, sorted.
func flwLatest(s *rdfSetup, t *testing.T) string {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	ot, ok := reg.ObjectTypeByName("PhysicalServer")
	attr := 0
	for _, p := range reg.EffectiveProperties(ot.ID) {
		if p.Name == "power_state" {
			attr = p.AttrNo
		}
	}
	snap, err := s.e.pst.Snapshot(s.e.ctx, graph.ReadPoint{KG: s.kg.ID, Kind: graph.ReadLatest})
	if err != nil || !ok || attr == 0 {
		t.Fatalf("the power state of a server (%d): %v", attr, err)
	}
	rows, err := snap.ScanObjects(s.e.ctx, graph.ObjectID{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, o := range rows {
		v, found, err := snap.Volatile(s.e.ctx, o.ID, attr)
		if err != nil {
			t.Fatal(err)
		}
		if found {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, o.ID.String()+" "+string(b))
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// A run whose server goes down at a boundary of its steps, inside a unit of a step, between two chunks of its apply or in its volatile
// values, and that another server takes over (ADR-0129): the run is left, not ended, and the server that takes it over ends it with the KG
// and the report a run that was not cut off has.

// flwCut is where a case cuts the run off: it arms the server with a hook that cancels the context given.
type flwCut struct {
	name  string
	stage ingest.RunStage
	arm   func(v *flwServer, cancel context.CancelFunc)
}

// flwAtNth is a hook that calls cancel the n-th time it is called.
func flwAtNth(n int, cancel context.CancelFunc) func() {
	seen := 0
	return func() {
		if seen++; seen == n {
			cancel()
		}
	}
}

// flwCuts are the cases, for a run whose apply has the chunks given: the renewals of the lease of the KG are one after each chunk and then
// one after each interval of the volatile values.
func flwCuts(chunks int) []flwCut {
	watch := func(set func(st *Store, seen identObserver), n int) func(*flwServer, context.CancelFunc) {
		return func(v *flwServer, cancel context.CancelFunc) { set(v.s.e.st, flwCutAt(n, cancel)) }
	}
	renewal := func(n int) func(*flwServer, context.CancelFunc) {
		return func(v *flwServer, cancel context.CancelFunc) {
			v.graph = &flwGraph{Store: v.s.e.pst, renewed: flwAtNth(n, cancel)}
		}
	}
	return []flwCut{
		{"the first statement of the identification", ingest.RunComputing, watch(func(st *Store, o identObserver) { st.identSeen = o }, 1)},
		{"inside the identification", ingest.RunComputing, watch(func(st *Store, o identObserver) { st.identSeen = o }, 9)},
		{"inside the objects", ingest.RunComputing, watch(func(st *Store, o identObserver) { st.rcpSeen = o }, 4)},
		{"inside the links", ingest.RunComputing, watch(func(st *Store, o identObserver) { st.rclSeen = o }, 3)},
		{"inside the isolation", ingest.RunComputing, watch(func(st *Store, o identObserver) { st.isoSeen = o }, 2)},
		{"inside the difference", ingest.RunComputing, watch(func(st *Store, o identObserver) { st.diffSeen = o }, 5)},
		{"before the apply", ingest.RunComputing, func(v *flwServer, cancel context.CancelFunc) {
			v.guard = &flwGuard{called: func(ingest.RunReport) { cancel() }}
		}},
		{"after the first chunk", ingest.RunApplying, renewal(1)},
		{"after the third chunk", ingest.RunApplying, renewal(3)},
		{"after the last chunk", ingest.RunApplying, renewal(chunks)},
		{"inside the cleaning", ingest.RunSettling, watch(func(st *Store, o identObserver) { st.stlSeen = o }, 6)},
	}
}

// flwReportText is a report as the JSON a REST answer would give.
func flwReportText(t *testing.T, r ingest.RunReport) string {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// [REQ-989] [REQ-990]
func TestFlwARunCutOffAnywhereIsLeftAndTheServerThatTakesItOverEndsItWithTheKGAndTheReportOfARunThatWasNot(t *testing.T) {
	texts, at := dfiParitySteps()[0], rdfT0
	ref := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	whole := flwWhole(flwServerOf(ref, t, "server-a", nil), t, texts, at).Report
	want := flwReportText(t, whole)
	if whole.Diff.Chunks < 4 {
		t.Fatalf("the run has %d chunks, too few to be cut between them", whole.Diff.Chunks)
	}
	for _, c := range flwCuts(whole.Diff.Chunks) {
		t.Run(c.name, func(t *testing.T) {
			s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
			ctx, cancel := context.WithCancel(s.e.ctx)
			defer cancel()
			v := flwServerOf(s, t, "server-a", nil)
			c.arm(v, cancel)
			v.clock.Set(at)
			l := flwOpen(v, t)
			res, err := flwFlowOf(v, texts).Run(ctx, l, nil)
			flwWatchAll(s.e.st, nil)
			if err != nil || res.Left != ingest.LeftShutdown || res.End.Stage != "" || flwStage(s, t, l.No) != c.stage {
				t.Fatalf("a run whose server went down came out as %+v (%v), and its record is %s", res, err, flwStage(s, t, l.No))
			}
			// the server that takes it over has another time: the run keeps its own
			w := flwServerOf(s, t, "server-b", nil)
			w.clock.Set(at.Add(5 * time.Hour))
			res, err = flwFlowOf(w, texts).Run(s.e.ctx, flwTakeOver(w, t, l.No), nil)
			if err != nil || res.End.Stage != ingest.RunSucceeded {
				t.Fatalf("the run taken over came out as %+v: %v", res, err)
			}
			if got := flwHashText(flwHead(w, t)); got != flwFrozen[0] {
				t.Errorf("the KG of the run taken over has the hash %s, and a run that was not cut off %s", got, flwFrozen[0])
			}
			if got := flwReportText(t, res.Report); got != want {
				t.Errorf("the report of the run taken over is\n%s\nand of a run that was not cut off\n%s", got, want)
			}
			if n := stlEmpty(s, t); n != 0 {
				t.Errorf("%d staged rows are left", n)
			}
		})
	}
}

// [REQ-989]
func TestFlwARunCutOffInItsVolatileValuesIsTakenOverAndWritesThemAllOnce(t *testing.T) {
	plan := func() *ingest.Plan { return pgiPlan(t, pgiSourceJSON, rcpVolatileMapping(t)) }
	ref := rdfNew(t, plan())
	r := flwServerOf(ref, t, "server-a", nil)
	r.sizes.VolatileLimit = 1
	whole := flwWhole(r, t, pgiAll(), rdfT0)
	refHash := flwHashText(flwHead(r, t))
	s := rdfNew(t, plan())
	ctx, cancel := context.WithCancel(s.e.ctx)
	defer cancel()
	v := flwServerOf(s, t, "server-a", nil)
	v.sizes.VolatileLimit = 1
	v.graph = &flwGraph{Store: s.e.pst, renewed: flwAtNth(whole.Report.Diff.Chunks+1, cancel)}
	l := flwOpen(v, t)
	res, err := flwFlowOf(v, pgiAll()).Run(ctx, l, nil)
	if err != nil || res.Left != ingest.LeftShutdown || flwStage(s, t, l.No) != ingest.RunVolatile {
		t.Fatalf("a run whose server went down in its volatile values came out as %+v (%v), and its record is %s", res, err, flwStage(s, t, l.No))
	}
	w := flwServerOf(s, t, "server-b", nil)
	w.sizes.VolatileLimit = 1
	res, err = flwFlowOf(w, pgiAll()).Run(s.e.ctx, flwTakeOver(w, t, l.No), nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run taken over came out as %+v: %v", res, err)
	}
	if got := flwHashText(flwHead(w, t)); got != refHash {
		t.Errorf("the KG of the run taken over has the hash %s, and a run that was not cut off %s", got, refHash)
	}
	got, want := flwLatest(s, t), flwLatest(ref, t)
	if got != want || !strings.Contains(got, `"on"`) || !strings.Contains(got, `"off"`) {
		t.Errorf("the volatile values are %q, and of a run that was not cut off %q", got, want)
	}
}
