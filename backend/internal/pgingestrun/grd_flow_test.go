package pgingestrun

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"strings"
	"testing"
	"time"
)

// grdRacks is the texts of the first source with the racks given and no server or virtual machine.
func grdRacks(n int) pgingestrig.PgiTexts {
	var b strings.Builder
	b.WriteString("rack_id,tag\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "R%d,T%d\n", i, i)
	}
	return pgingestrig.PgiTexts{"ds_rk": b.String(), "ds_sv": "asset_id,mfr,serial,rack_tag,pos,flag\n", "ds_vm": "uuid\n"}
}

// grdPermanent is a digest of what a run must not change before its apply: the raw records, the references, the problems and the waits of
// the KG, and the state of the sources and of their datasets.
func grdPermanent(s *pgingestrig.RdfSetup, t *testing.T) string {
	t.Helper()
	var parts []string
	for _, table := range []string{pgschema.TableRawRecord, pgschema.TableRecordRef, pgschema.TableRecordProblem, pgschema.TableRecordWait} {
		parts = append(parts, s.E.Text(t, fmt.Sprintf(`SELECT count(*) || ':' || md5(coalesce(string_agg(x::text, '|' ORDER BY x::text), '')) FROM "s_%d".%s x`, s.Ref.KGNo, table)))
	}
	for _, table := range []string{pgschema.TableSourceState, pgschema.TableSourceDataset} {
		parts = append(parts, s.E.Text(t, `SELECT md5(string_agg(x::text, '|' ORDER BY x::text)) FROM `+table+` x`))
	}
	return strings.Join(parts, " ")
}

// grdMarks is the two marks of the source of the setup, as "full_receive full_compute".
func grdMarks(s *pgingestrig.RdfSetup, t *testing.T) string {
	t.Helper()
	return s.E.Text(t, `SELECT full_receive || ' ' || full_compute FROM source_state WHERE src_no = $1`, s.Ref.SrcNo)
}

// grdReport is the report of a run as a REST answer gives it, without the fingerprint of its difference: the fingerprint is a chain over rows
// that carry the numbers of the objects (ADR-0127), which a run that was stopped before took from the sequence.
func grdReport(t *testing.T, r ingest.RunReport) string {
	t.Helper()
	r.Diff.Fingerprint = ""
	return flwReportText(t, r)
}

// [REQ-993] [REQ-994]
func TestGrdTheServiceStopsAFirstApplyAndTheRunChangesNothingPermanentAndTheSameInputAcceptedEndsAsARunWithNoGuard(t *testing.T) {
	texts := dfiParitySteps()[0]
	// the command line lets a first apply go: the run is the one a run with no guard is
	ref := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	w := pgingestrig.FlwServerOf(ref, t, "server-b", nil)
	_, want := pgingestrig.GrdGo(w, t, texts, pgingestrig.RdfT0, pgingestrig.GrdSafeguard(ref, t, ingest.CommandLinePolicy))
	if want.End.Stage != ingest.RunSucceeded || pgingestrig.FlwHashText(pgingestrig.FlwHead(w, t)) != flwFrozen[0] || flwReportText(t, want.Report) != flwFrozenReport {
		t.Fatalf("a first apply on the command line came out as %+v", want)
	}
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	before := grdPermanent(s, t)
	l, res := pgingestrig.GrdGo(v, t, texts, pgingestrig.RdfT0, pgingestrig.GrdSafeguard(s, t, ingest.ServicePolicy))
	if res.End.Stage != ingest.RunCanceled || res.End.Code != string(ingest.CodeGuardStop) || flwStage(s, t, l.No) != ingest.RunCanceled {
		t.Fatalf("a first apply under the service came out as %+v", res)
	}
	if got := pgingestrig.GrdCounts(s, t, l.No, "guard"); got != `[{"code": "first_apply", "stop": true}]` {
		t.Errorf("the run keeps the verdict %s", got)
	}
	if s.E.Text(t, `SELECT end_code FROM sync_run WHERE run_no = $1`, l.No) != string(ingest.CodeGuardStop) || stlEmpty(s, t) != 0 {
		t.Error("the stopped run is not ended with its code, or left staged rows")
	}
	if after := grdPermanent(s, t); after != before {
		t.Errorf("the stopped run changed what is kept:\n%s\n%s", before, after)
	}
	if h, err := s.E.Pst.Head(s.E.Ctx, s.Kg.ID); err != nil || h.AppliedSeq != 0 {
		t.Errorf("the stopped run applied: %+v %v", h, err)
	}
	// the service lets it go when it is accepted, and the run is the one a run with no guard is
	_, accepted := pgingestrig.GrdGo(v, t, texts, pgingestrig.RdfT0, pgingestrig.GrdSafeguard(s, t, ingest.ServicePolicy, ingest.GuardFirstApply))
	if accepted.End.Stage != ingest.RunSucceeded || pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)) != flwFrozen[0] || pgingestrig.GrdContent(s, t) != pgingestrig.GrdContent(ref, t) {
		t.Fatalf("the accepted run came out as %+v with %s", accepted, pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)))
	}
	if got, exp := grdReport(t, accepted.Report), grdReport(t, want.Report); got != exp {
		t.Errorf("the report of the accepted run is\n%s\nand of a run with no guard\n%s", got, exp)
	}
}

// [REQ-993] [REQ-994]
func TestGrdTheCommandLineStopsAMassLossOfATypeWithItsNumbersAndTheSameRunAcceptedRetiresAsARunWithNoGuard(t *testing.T) {
	plan := pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire)
	steps := []pgingestrig.PgiTexts{grdRacks(8), grdRacks(3), grdRacks(3), grdRacks(3)}
	ref := pgingestrig.RdfNew(t, plan)
	w := pgingestrig.FlwServerOf(ref, t, "server-b", nil)
	var want ingest.FlowResult
	for n, texts := range steps {
		_, want = pgingestrig.GrdGo(w, t, texts, pgingestrig.GrdAt(n), nil)
	}
	if want.Report.Diff.RetiredObjects != 5 {
		t.Fatalf("the last run retired %d racks", want.Report.Diff.RetiredObjects)
	}
	s := pgingestrig.RdfNew(t, plan)
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	cli := pgingestrig.GrdSafeguard(s, t, ingest.CommandLinePolicy)
	for n, texts := range steps[:3] {
		if _, res := pgingestrig.GrdGo(v, t, texts, pgingestrig.GrdAt(n), cli); res.End.Stage != ingest.RunSucceeded {
			t.Fatalf("run %d came out as %+v", n, res)
		}
	}
	before := grdPermanent(s, t)
	l, res := pgingestrig.GrdGo(v, t, steps[3], pgingestrig.GrdAt(3), cli)
	if res.End.Code != string(ingest.CodeGuardStop) || pgingestrig.GrdCounts(s, t, l.No, "guard") != `[{"code": "mass_loss", "live": 8, "stop": true, "type": "Rack", "closed": 5}]` {
		t.Fatalf("the mass loss came out as %+v: %s", res.End, pgingestrig.GrdCounts(s, t, l.No, "guard"))
	}
	if after := grdPermanent(s, t); after != before {
		t.Errorf("the stopped run changed what is kept:\n%s\n%s", before, after)
	}
	// the same input again, the mass loss accepted: the KG and the report are the ones of the run that had no guard
	_, res = pgingestrig.GrdGo(v, t, steps[3], pgingestrig.GrdAt(3), pgingestrig.GrdSafeguard(s, t, ingest.CommandLinePolicy, ingest.GuardMassLoss))
	if res.End.Stage != ingest.RunSucceeded || !pgingestrig.FlwHead(v, t).Equal(pgingestrig.FlwHead(w, t)) {
		t.Fatalf("the accepted run came out as %+v with %s, and the run with no guard %s", res, pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)), pgingestrig.FlwHashText(pgingestrig.FlwHead(w, t)))
	}
	if got, exp := flwReportText(t, res.Report), flwReportText(t, want.Report); got != exp {
		t.Errorf("the report of the accepted run is\n%s\nand of the run with no guard\n%s", got, exp)
	}
}

// [REQ-995]
func TestGrdTheStoreOfTheKGFindsTheRunOfAnApplyByTheNameTheRunnerGivesIt(t *testing.T) {
	e := pgingestrig.PgiOpen(t)
	for apply, want := range map[string]string{ingest.ApplyIDOf(42): "42", ingest.ApplyIDOf(0): "0", "run-": "", "run-1x": "", "devload-3": "", "run-1234567890123456789": ""} {
		if got := e.Text(t, `SELECT `+pgschema.RunOfApplySQL(`$1::text`)+`::text`, apply); got != want {
			t.Errorf("the apply %q names the run %q, not %q", apply, got, want)
		}
	}
}

// [REQ-995]
func TestGrdTheFirstRunOfANewSourceComputesEverythingAndTheCleaningPutsOutTheMarksThatTheNextRunsDoNotSee(t *testing.T) {
	steps := dfiParitySteps()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	l, res := pgingestrig.GrdGo(v, t, steps[0], pgingestrig.GrdAt(0), nil)
	marks := fmt.Sprintf(`{"first": true, "rules": %d, "marked": [%d], "generation": 1, "set_changed": false, "full_compute": true, "full_receive": true, "rules_changed": false}`,
		ingest.ComputationRules, s.Ref.SrcNo)
	if res.End.Stage != ingest.RunSucceeded || pgingestrig.GrdCounts(s, t, l.No, "marks") != marks || pgingestrig.GrdCounts(s, t, l.No, "identify,full") != "true" ||
		pgingestrig.GrdCounts(s, t, l.No, "expand,full") != "true" {
		t.Fatalf("the first run of a new source read %s and computed everything %s", pgingestrig.GrdCounts(s, t, l.No, "marks"), pgingestrig.GrdCounts(s, t, l.No, "identify,full"))
	}
	if grdMarks(s, t) != "false false" {
		t.Errorf("the marks after the first run are %s", grdMarks(s, t))
	}
	l, res = pgingestrig.GrdGo(v, t, steps[1], pgingestrig.GrdAt(1), nil)
	if res.End.Stage != ingest.RunSucceeded || pgingestrig.GrdCounts(s, t, l.No, "identify,full") != "" || pgingestrig.GrdCounts(s, t, l.No, "marks,full_compute") != "false" ||
		pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)) != flwFrozen[1] {
		t.Errorf("the second run computed everything: %s %s", pgingestrig.GrdCounts(s, t, l.No, "identify,full"), pgingestrig.GrdCounts(s, t, l.No, "marks"))
	}
	st, err := s.E.St.RunState(s.E.Ctx, l.No)
	if err != nil || st.Marks != (ingest.SourceMarks{}) {
		t.Errorf("the state of the second run says the marks %+v: %v", st.Marks, err)
	}
}

// [REQ-995]
func TestGrdARestoreMarksTheSourcesAndTheFirstRunAfterItComputesEverythingAndPutsTheMarksOut(t *testing.T) {
	steps := dfiParitySteps()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	pgingestrig.GrdGo(v, t, steps[0], pgingestrig.GrdAt(0), nil)
	h, err := s.E.Pst.Head(s.E.Ctx, s.Kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	pgingestrig.GrdGo(v, t, steps[1], pgingestrig.GrdAt(1), nil)
	if _, err := v.App.Restore(s.E.Ctx, s.Kg.ID, h.ReadableThrough); err != nil {
		t.Fatal(err)
	}
	// the KG is the one of the first run again; the definitions are the ones of the run applied then, so the source is not received whole
	if pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)) != flwFrozen[0] || grdMarks(s, t) != "false true" {
		t.Fatalf("after the restore the KG is %s and the marks %s", pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)), grdMarks(s, t))
	}
	// the run after the restore computes everything, and the cleaning puts the marks out (a link the restore brought back that no reference
	// names is not closed by it: the known limit of ADR-0130, so the KG is not held to the one of the runs with no restore here)
	l, res := pgingestrig.GrdGo(v, t, steps[2], pgingestrig.GrdAt(2), nil)
	if res.End.Stage != ingest.RunSucceeded || pgingestrig.GrdCounts(s, t, l.No, "identify,full") != "true" || pgingestrig.GrdCounts(s, t, l.No, "expand,full") != "true" ||
		pgingestrig.GrdCounts(s, t, l.No, "marks,generation") != "2" || grdMarks(s, t) != "false false" {
		t.Errorf("the run after the restore came out as %s, computing everything %s, the marks %s", res.End.Stage, pgingestrig.GrdCounts(s, t, l.No, "identify,full"), grdMarks(s, t))
	}
	pgingestrig.FlwHead(v, t) // the KG is what its head says
	// and a computation of everything of that state has no row of difference
	s.E.Exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, s.Ref.SrcNo)
	if _, again := pgingestrig.GrdGo(v, t, steps[2], pgingestrig.GrdAt(2).Add(time.Hour), nil); again.Report.Diff.Rows != 0 {
		t.Errorf("a computation of everything after the run after the restore has %d rows", again.Report.Diff.Rows)
	}
	// a restore to before any run of the new flow: the definitions then are not known, so the source is received whole too
	if _, err := v.App.Restore(s.E.Ctx, s.Kg.ID, 0); err != nil || grdMarks(s, t) != "true true" {
		t.Errorf("a restore to the start left the marks %s: %v", grdMarks(s, t), err)
	}
}

// [REQ-995] [REQ-993] [REQ-415]
func TestGrdARunWithOtherDefinitionsComputesEverythingAndARestoreToTheRunOfTheFormerOnesReceivesTheSourceWhole(t *testing.T) {
	steps := dfiParitySteps()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, pgingestrig.RclMappingA))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	pgingestrig.GrdGo(v, t, steps[0], pgingestrig.GrdAt(0), nil)
	h, err := s.E.Pst.Head(s.E.Ctx, s.Kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	// the mapping that retires: another definition set, which the service stops for and which computes everything
	w := pgingestrig.FlwServerOf(s, t, "server-a", map[int64]*ingest.Plan{s.Ref.SrcNo: pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire)})
	l, res := pgingestrig.GrdGo(w, t, steps[1], pgingestrig.GrdAt(1), pgingestrig.GrdSafeguard(s, t, ingest.ServicePolicy))
	if res.End.Code != string(ingest.CodeGuardStop) || pgingestrig.GrdCounts(s, t, l.No, "guard") != `[{"code": "definitions_changed", "stop": true}]` {
		t.Fatalf("a run with other definitions came out as %+v: %s", res.End, pgingestrig.GrdCounts(s, t, l.No, "guard"))
	}
	l, res = pgingestrig.GrdGo(w, t, steps[1], pgingestrig.GrdAt(1), pgingestrig.GrdSafeguard(s, t, ingest.ServicePolicy, ingest.GuardDefinitionsChanged))
	if res.End.Stage != ingest.RunSucceeded || pgingestrig.GrdCounts(s, t, l.No, "marks,set_changed") != "true" || pgingestrig.GrdCounts(s, t, l.No, "identify,full") != "true" {
		t.Fatalf("the run with other definitions accepted came out as %+v, computing everything %s", res.End, pgingestrig.GrdCounts(s, t, l.No, "identify,full"))
	}
	if _, err := w.App.Restore(s.E.Ctx, s.Kg.ID, h.ReadableThrough); err != nil || grdMarks(s, t) != "true true" {
		t.Errorf("a restore to the run of the former definitions left the marks %s: %v", grdMarks(s, t), err)
	}
}

// [REQ-995] [REQ-415]
func TestGrdASourceReceivedWholeTakesAgainTheRecordsKeptUnderAnotherDeclarationAndTheMarkStaysWhileADatasetIsLeftOut(t *testing.T) {
	texts := dfiParitySteps()[0]
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	pgingestrig.GrdGo(v, t, texts, pgingestrig.GrdAt(0), nil)
	// the declaration of the racks is another one now
	s.E.Exec(t, `UPDATE source_dataset SET decl_rev = 1 WHERE dataset_no = $1`, s.RdfNo("ds_rk"))
	_, res := pgingestrig.GrdGo(v, t, texts, pgingestrig.GrdAt(1), nil)
	if d := res.Report.Datasets[0]; d.Dataset != "ds_rk" || d.Unchanged != 3 || d.Modified != 0 {
		t.Fatalf("a source not received whole compared the racks as %+v", d)
	}
	s.E.Exec(t, `UPDATE source_state SET full_receive = true WHERE src_no = $1`, s.Ref.SrcNo)
	_, res = pgingestrig.GrdGo(v, t, texts, pgingestrig.GrdAt(2), nil)
	rk, sv := res.Report.Datasets[0], res.Report.Datasets[1]
	if rk.Modified != 3 || rk.Unchanged != 0 || sv.Unchanged != 3 || sv.Modified != 0 || grdMarks(s, t) != "false false" {
		t.Errorf("a source received whole compared the racks as %+v and the servers as %+v, the marks %s", rk, sv, grdMarks(s, t))
	}
	if n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM %s WHERE dataset_no = $1 AND decl_rev = 1`, pgingestrig.PgiTable(s.Ref, pgschema.TableRawRecord)), s.RdfNo("ds_rk")); n != 3 {
		t.Errorf("%d racks are kept under the declaration of now", n)
	}
	if pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)) != flwFrozen[0] {
		t.Errorf("the KG of the source received whole is %s", pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)))
	}
	// a dataset left out whole (its header is not the declared one): the source was not received whole, and stays marked
	s.E.Exec(t, `UPDATE source_state SET full_receive = true WHERE src_no = $1`, s.Ref.SrcNo)
	part := pgingestrig.PgiTexts{"ds_rk": texts["ds_rk"], "ds_sv": texts["ds_sv"], "ds_vm": "other\nu1\n"}
	if _, res := pgingestrig.GrdGo(v, t, part, pgingestrig.GrdAt(3), nil); res.End.Stage != ingest.RunSucceeded || res.Report.Coverage.Incomplete != 1 || grdMarks(s, t) != "true false" {
		t.Errorf("a run that left a dataset out came out as %s (%+v) with the marks %s", res.End.Stage, res.Report.Coverage, grdMarks(s, t))
	}
}
