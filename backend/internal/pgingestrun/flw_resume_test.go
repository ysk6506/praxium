package pgingestrun

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"sort"
	"strings"
	"testing"
	"time"
)

// flwLatest is what readers see of the power state of the servers of the KG, a volatile value: each server's id and its value, sorted.
func flwLatest(s *pgingestrig.RdfSetup, t *testing.T) string {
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
	snap, err := s.E.Pst.Snapshot(s.E.Ctx, graph.ReadPoint{KG: s.Kg.ID, Kind: graph.ReadLatest})
	if err != nil || !ok || attr == 0 {
		t.Fatalf("the power state of a server (%d): %v", attr, err)
	}
	rows, err := snap.ScanObjects(s.E.Ctx, graph.ObjectID{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, o := range rows {
		v, found, err := snap.Volatile(s.E.Ctx, o.ID, attr)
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

// flwCut is where a case cuts the run off: it arms the server with a hook that cancels the context given.
type flwCut struct {
	name  string
	stage ingest.RunStage
	arm   func(v *pgingestrig.FlwServer, cancel context.CancelFunc)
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

// flwWatch is a cut at the n-th statement of the step whose hook set sets.
func flwWatch(set func(st *pgingest.Store, seen pgingest.IdentObserver), n int) func(*pgingestrig.FlwServer, context.CancelFunc) {
	return func(v *pgingestrig.FlwServer, cancel context.CancelFunc) { set(v.S.E.St, flwCutAt(n, cancel)) }
}

// flwRenewal is a cut at the n-th renewal of the lease of the KG of the server: one after each chunk of the apply, and then one after each
// interval of the volatile values.
func flwRenewal(n int) func(*pgingestrig.FlwServer, context.CancelFunc) {
	return func(v *pgingestrig.FlwServer, cancel context.CancelFunc) {
		v.Graph = &flwGraph{Store: v.S.E.Pst, renewed: flwAtNth(n, cancel)}
	}
}

// flwFrozenReport is the report of the first capture of the parity steps run to its end at rdfT0, as a REST answer gives it (ADR-0129): a
// run that was cut off and taken over has it too. source_revision, fates and other_sources are the fields of ADR-0196.
const flwFrozenReport = `{"at":"2031-01-01T00:00:00Z","source_revision":"a6c8a1a0c86205095dad27e05321e141c20d77fcdee6b6324b93948d089614c0","datasets":[` +
	`{"dataset":"ds_rk","pages":2,"records":3,"unreadable":0,"skipped":0,"coverage":"complete","added":3,"modified":0,"unchanged":0,"deleted":0,"unseen":0,"returned":0,"duplicates":0,"released":0,"fates":{"used":3,"filtered":0,"problem":0,"unused":0}},` +
	`{"dataset":"ds_sv","pages":2,"records":3,"unreadable":0,"skipped":0,"coverage":"complete","added":3,"modified":0,"unchanged":0,"deleted":0,"unseen":0,"returned":0,"duplicates":0,"released":0,"fates":{"used":3,"filtered":0,"problem":0,"unused":0}},` +
	`{"dataset":"ds_vm","pages":1,"records":2,"unreadable":0,"skipped":0,"coverage":"complete","added":2,"modified":0,"unchanged":0,"deleted":0,"unseen":0,"returned":0,"duplicates":0,"released":0,"fates":{"used":2,"filtered":0,"problem":0,"unused":0}}],` +
	`"coverage":{"complete":3,"seen_only":0,"incomplete":0},` +
	`"identify":{"bound":8,"new_objects":8,"new_keys":8,"dropped":0,"unresolved":0,"lost_claims":0,"left":0,"unsettled":0},` +
	`"expand":{"everything":0,"old_objects":0,"expand_retiring_new":0},` +
	`"recompute":{"objects":8,"recompute_retiring_all":0,"empty":0,"left":0,"too_many":0,"unreadable":0,"isolated":0,"multi_source_attributes":0,"decided_by_source_id":0},` +
	`"links":{"links":3,"missing":0,"ambiguous":0,"conflicts":0,"lost":0},"isolate":{"idents":0,"missing":0,"retiring":0,"cardinality":0},` +
	`"diff":{"rows":21,"chunks":13,"fingerprint":"c25e03a1e5b8","retired_objects":0,"tally":[` +
	`{"kind":"object","type":"Rack","change":"added","rows":3},{"kind":"object","type":"PhysicalServer","change":"added","rows":3},` +
	`{"kind":"object","type":"VirtualMachine","change":"added","rows":2},{"kind":"key","type":"Rack","change":"added","rows":3},` +
	`{"kind":"key","type":"PhysicalServer","change":"added","rows":3},{"kind":"key","type":"VirtualMachine","change":"added","rows":2},` +
	`{"kind":"link","type":"MOUNTED_IN","change":"added","rows":3},{"kind":"identifier","type":"VirtualMachine","change":"added","rows":2}]},` +
	`"problems":[],"other_sources":[],"warnings":[]}`

// flwReportText is a report as the JSON a REST answer would give.
func flwReportText(t *testing.T, r ingest.RunReport) string {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// flwChain runs the first capture of the parity steps, cut off by each cut in turn: a server after another takes the run over (each with a
// later clock: the run keeps its own time), and the last one ends it. The run ends with the KG and the report of a run that was not cut off.
func flwChain(t *testing.T, cuts []flwCut) {
	t.Helper()
	texts := dfiParitySteps()[0]
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	var l ingest.RunLease
	for i, c := range append(cuts, flwCut{name: "the end"}) {
		v := pgingestrig.FlwServerOf(s, t, fmt.Sprintf("server-%d", i), nil)
		v.Clock.Set(pgingestrig.RdfT0.Add(time.Duration(i) * 5 * time.Hour))
		if i == 0 {
			l = pgingestrig.FlwOpen(v, t)
		} else {
			l = flwTakeOver(v, t, l.No)
		}
		ctx, cancel := context.WithCancel(s.E.Ctx)
		if c.arm != nil {
			c.arm(v, cancel)
		}
		res, err := pgingestrig.FlwFlowOf(v, texts).Run(ctx, l, nil)
		cancel()
		flwWatchAll(s.E.St, nil)
		if c.arm == nil {
			if err != nil || res.End.Stage != ingest.RunSucceeded {
				t.Fatalf("the run taken over came out as %+v: %v", res, err)
			}
			if got := flwReportText(t, res.Report); got != flwFrozenReport {
				t.Errorf("the report of the run taken over is\n%s\nand of a run that was not cut off\n%s", got, flwFrozenReport)
			}
			break
		}
		if err != nil || res.Left != ingest.LeftShutdown || res.End.Stage != "" || flwStage(s, t, l.No) != c.stage {
			t.Fatalf("%s: a run whose server went down came out as %+v (%v), and its record is %s", c.name, res, err, flwStage(s, t, l.No))
		}
	}
	if got := pgingestrig.FlwHashText(pgingestrig.FlwHead(pgingestrig.FlwServerOf(s, t, "reader", nil), t)); got != flwFrozen[0] {
		t.Errorf("the KG of the run taken over has the hash %s, and a run that was not cut off %s", got, flwFrozen[0])
	}
	if n := stlEmpty(s, t); n != 0 {
		t.Errorf("%d staged rows are left", n)
	}
}

// [REQ-989] [REQ-990] [REQ-637]
func TestFlwARunCutOffInEachStepOfItsComputingIsTakenOverAndEndsWithTheKGAndTheReportOfARunThatWasNot(t *testing.T) {
	flwChain(t, []flwCut{
		{"the first statement of the identification", ingest.RunComputing, flwWatch(func(st *pgingest.Store, o pgingest.IdentObserver) { st.IdentSeen = o }, 1)},
		{"inside the identification", ingest.RunComputing, flwWatch(func(st *pgingest.Store, o pgingest.IdentObserver) { st.IdentSeen = o }, 9)},
		{"inside the objects", ingest.RunComputing, flwWatch(func(st *pgingest.Store, o pgingest.IdentObserver) { st.RcpSeen = o }, 4)},
		{"inside the links", ingest.RunComputing, flwWatch(func(st *pgingest.Store, o pgingest.IdentObserver) { st.RclSeen = o }, 3)},
		{"inside the isolation", ingest.RunComputing, flwWatch(func(st *pgingest.Store, o pgingest.IdentObserver) { st.IsoSeen = o }, 2)},
		{"inside the difference", ingest.RunComputing, flwWatch(func(st *pgingest.Store, o pgingest.IdentObserver) { st.DiffSeen = o }, 5)},
	})
}

// [REQ-989] [REQ-990] [REQ-637] [REQ-649] [REQ-417]
func TestFlwARunCutOffBeforeItsApplyBetweenItsChunksAndInItsCleaningIsTakenOverAndEndsWithTheKGAndTheReportOfARunThatWasNot(t *testing.T) {
	// the first capture has 13 chunks: the cuts are before the first, after the first, after the third, after the last
	flwChain(t, []flwCut{
		{"before the apply", ingest.RunComputing, func(v *pgingestrig.FlwServer, cancel context.CancelFunc) {
			v.Guard = &flwGuard{called: func(ingest.RunReport) { cancel() }}
		}},
		{"after the first chunk", ingest.RunApplying, flwRenewal(1)},
		{"after the third chunk", ingest.RunApplying, flwRenewal(2)},
		{"after the last chunk", ingest.RunApplying, flwRenewal(10)},
		{"inside the cleaning", ingest.RunSettling, flwWatch(func(st *pgingest.Store, o pgingest.IdentObserver) { st.StlSeen = o }, 6)},
	})
}

// [REQ-989] [REQ-637] [REQ-649]
func TestFlwARunCutOffInItsVolatileValuesIsTakenOverAndWritesThemAllOnce(t *testing.T) {
	plan := func() *ingest.Plan {
		return pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.RcpVolatileMapping(t))
	}
	ref := pgingestrig.RdfNew(t, plan())
	r := pgingestrig.FlwServerOf(ref, t, "server-a", nil)
	r.Sizes.VolatileLimit = 1
	whole := pgingestrig.FlwWhole(r, t, pgingestrig.PgiAll(), pgingestrig.RdfT0)
	refHash := pgingestrig.FlwHashText(pgingestrig.FlwHead(r, t))
	s := pgingestrig.RdfNew(t, plan())
	ctx, cancel := context.WithCancel(s.E.Ctx)
	defer cancel()
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	v.Sizes.VolatileLimit = 1
	v.Graph = &flwGraph{Store: s.E.Pst, renewed: flwAtNth(whole.Report.Diff.Chunks+1, cancel)}
	l := pgingestrig.FlwOpen(v, t)
	res, err := pgingestrig.FlwFlowOf(v, pgingestrig.PgiAll()).Run(ctx, l, nil)
	if err != nil || res.Left != ingest.LeftShutdown || flwStage(s, t, l.No) != ingest.RunVolatile {
		t.Fatalf("a run whose server went down in its volatile values came out as %+v (%v), and its record is %s", res, err, flwStage(s, t, l.No))
	}
	w := pgingestrig.FlwServerOf(s, t, "server-b", nil)
	w.Sizes.VolatileLimit = 1
	res, err = pgingestrig.FlwFlowOf(w, pgingestrig.PgiAll()).Run(s.E.Ctx, flwTakeOver(w, t, l.No), nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run taken over came out as %+v: %v", res, err)
	}
	if got := pgingestrig.FlwHashText(pgingestrig.FlwHead(w, t)); got != refHash {
		t.Errorf("the KG of the run taken over has the hash %s, and a run that was not cut off %s", got, refHash)
	}
	got, want := flwLatest(s, t), flwLatest(ref, t)
	if got != want || !strings.Contains(got, `"on"`) || !strings.Contains(got, `"off"`) {
		t.Errorf("the volatile values are %q, and of a run that was not cut off %q", got, want)
	}
}
