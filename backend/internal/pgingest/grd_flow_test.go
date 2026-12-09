package pgingest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The safeguards, the marks of the sources, the identification of everything and the discard on a real server (ADR-0130). Every helper here
// starts with grd, so that none meets a name of another test file of this folder; they declare no method.

// grdRacks is the texts of the first source with the racks given and no server or virtual machine.
func grdRacks(n int) pgiTexts {
	var b strings.Builder
	b.WriteString("rack_id,tag\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "R%d,T%d\n", i, i)
	}
	return pgiTexts{"ds_rk": b.String(), "ds_sv": "asset_id,mfr,serial,rack_tag,pos,flag\n", "ds_vm": "uuid\n"}
}

// grdAt is the time of the n-th run of a test: 13 hours apart, so that a record not shown for three runs waits more than a day and retires.
func grdAt(n int) time.Time { return rdfT0.Add(time.Duration(n) * 13 * time.Hour) }

// grdGo opens a run of the texts by the server at the time and runs it with the guard given.
func grdGo(v *flwServer, t *testing.T, texts pgiTexts, at time.Time, guard ingest.Guard) (ingest.RunLease, ingest.FlowResult) {
	t.Helper()
	v.clock.Set(at)
	v.guard = guard
	l := flwOpen(v, t)
	res, err := flwFlowOf(v, texts).Run(v.s.e.ctx, l, nil)
	if err != nil {
		t.Fatalf("the run at %s: %v", at, err)
	}
	return l, res
}

// grdSafeguard is the safeguards of the policy given (made with what it accepts), counting on the store of the setup.
func grdSafeguard(s *rdfSetup, t *testing.T, policy func([]string) (ingest.GuardPolicy, error), accept ...string) *ingest.Safeguard {
	t.Helper()
	p, err := policy(accept)
	if err != nil {
		t.Fatal(err)
	}
	return &ingest.Safeguard{Policy: p, Live: s.e.st}
}

// grdPermanent is a digest of what a run must not change before its apply: the raw records, the references, the problems and the waits of
// the KG, and the state of the sources and of their datasets.
func grdPermanent(s *rdfSetup, t *testing.T) string {
	t.Helper()
	var parts []string
	for _, table := range []string{pgschema.TableRawRecord, pgschema.TableRecordRef, pgschema.TableRecordProblem, pgschema.TableRecordWait} {
		parts = append(parts, s.e.text(t, fmt.Sprintf(`SELECT count(*) || ':' || md5(coalesce(string_agg(x::text, '|' ORDER BY x::text), '')) FROM "s_%d".%s x`, s.ref.KGNo, table)))
	}
	for _, table := range []string{pgschema.TableSourceState, pgschema.TableSourceDataset} {
		parts = append(parts, s.e.text(t, `SELECT md5(string_agg(x::text, '|' ORDER BY x::text)) FROM `+table+` x`))
	}
	return strings.Join(parts, " ")
}

// grdMarks is the two marks of the source of the setup, as "full_receive full_compute".
func grdMarks(s *rdfSetup, t *testing.T) string {
	t.Helper()
	return s.e.text(t, `SELECT full_receive || ' ' || full_compute FROM source_state WHERE src_no = $1`, s.ref.SrcNo)
}

// grdReport is the report of a run as a REST answer gives it, without the fingerprint of its difference: the fingerprint is a chain over rows
// that carry the numbers of the objects (ADR-0127), which a run that was stopped before took from the sequence.
func grdReport(t *testing.T, r ingest.RunReport) string {
	t.Helper()
	r.Diff.Fingerprint = ""
	return flwReportText(t, r)
}

// grdContent is what the KG holds, by the ids of its objects and the ends of its links (not the ids of the links, which come of the history
// of the references): the objects with their type and name, the links by their ends and type, and the identifiers.
func grdContent(s *rdfSetup, t *testing.T) string {
	t.Helper()
	k := s.ref.KGNo
	return s.e.text(t, fmt.Sprintf(`SELECT string_agg(x, E'\n' ORDER BY x) FROM (
		SELECT 'o ' || ref || ' ' || type_no || ' ' || name || CASE WHEN retired_seq IS NULL THEN '' ELSE ' retired' END AS x FROM "s_%[1]d".object
		UNION ALL SELECT 'l ' || a.ref || ' ' || l.type_no || ' ' || b.ref FROM "s_%[1]d".link l JOIN "s_%[1]d".object a ON a.obj_no = l.src JOIN "s_%[1]d".object b ON b.obj_no = l.dst
		UNION ALL SELECT 'i ' || o.ref || ' ' || i.scheme || '=' || i.value FROM "s_%[1]d".object_identifier i JOIN "s_%[1]d".object o ON o.obj_no = i.obj_no WHERE i.seq_to IS NULL) y`, k))
}

// grdCounts is a part of the counts of a run, as text.
func grdCounts(s *rdfSetup, t *testing.T, run int64, path string) string {
	t.Helper()
	return s.e.text(t, `SELECT counts #>> $2::text[] FROM sync_run WHERE run_no = $1`, run, "{"+path+"}")
}

// [REQ-993] [REQ-994]
func TestGrdTheServiceStopsAFirstApplyAndTheRunChangesNothingPermanentAndTheSameInputAcceptedEndsAsARunWithNoGuard(t *testing.T) {
	texts := dfiParitySteps()[0]
	// the command line lets a first apply go: the run is the one a run with no guard is
	ref := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	w := flwServerOf(ref, t, "server-b", nil)
	_, want := grdGo(w, t, texts, rdfT0, grdSafeguard(ref, t, ingest.CommandLinePolicy))
	if want.End.Stage != ingest.RunSucceeded || flwHashText(flwHead(w, t)) != flwFrozen[0] || flwReportText(t, want.Report) != flwFrozenReport {
		t.Fatalf("a first apply on the command line came out as %+v", want)
	}
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	before := grdPermanent(s, t)
	l, res := grdGo(v, t, texts, rdfT0, grdSafeguard(s, t, ingest.ServicePolicy))
	if res.End.Stage != ingest.RunCanceled || res.End.Code != string(ingest.CodeGuardStop) || flwStage(s, t, l.No) != ingest.RunCanceled {
		t.Fatalf("a first apply under the service came out as %+v", res)
	}
	if got := grdCounts(s, t, l.No, "guard"); got != `[{"code": "first_apply", "stop": true}]` {
		t.Errorf("the run keeps the verdict %s", got)
	}
	if s.e.text(t, `SELECT end_code FROM sync_run WHERE run_no = $1`, l.No) != string(ingest.CodeGuardStop) || stlEmpty(s, t) != 0 {
		t.Error("the stopped run is not ended with its code, or left staged rows")
	}
	if after := grdPermanent(s, t); after != before {
		t.Errorf("the stopped run changed what is kept:\n%s\n%s", before, after)
	}
	if h, err := s.e.pst.Head(s.e.ctx, s.kg.ID); err != nil || h.AppliedSeq != 0 {
		t.Errorf("the stopped run applied: %+v %v", h, err)
	}
	// the service lets it go when it is accepted, and the run is the one a run with no guard is
	_, accepted := grdGo(v, t, texts, rdfT0, grdSafeguard(s, t, ingest.ServicePolicy, ingest.GuardFirstApply))
	if accepted.End.Stage != ingest.RunSucceeded || flwHashText(flwHead(v, t)) != flwFrozen[0] || grdContent(s, t) != grdContent(ref, t) {
		t.Fatalf("the accepted run came out as %+v with %s", accepted, flwHashText(flwHead(v, t)))
	}
	if got, exp := grdReport(t, accepted.Report), grdReport(t, want.Report); got != exp {
		t.Errorf("the report of the accepted run is\n%s\nand of a run with no guard\n%s", got, exp)
	}
}

// [REQ-993] [REQ-994]
func TestGrdTheCommandLineStopsAMassLossOfATypeWithItsNumbersAndTheSameRunAcceptedRetiresAsARunWithNoGuard(t *testing.T) {
	plan := pgiPlan(t, rclSourceA, dfiMappingRetire)
	steps := []pgiTexts{grdRacks(8), grdRacks(3), grdRacks(3), grdRacks(3)}
	ref := rdfNew(t, plan)
	w := flwServerOf(ref, t, "server-b", nil)
	var want ingest.FlowResult
	for n, texts := range steps {
		_, want = grdGo(w, t, texts, grdAt(n), nil)
	}
	if want.Report.Diff.RetiredObjects != 5 {
		t.Fatalf("the last run retired %d racks", want.Report.Diff.RetiredObjects)
	}
	s := rdfNew(t, plan)
	v := flwServerOf(s, t, "server-a", nil)
	cli := grdSafeguard(s, t, ingest.CommandLinePolicy)
	for n, texts := range steps[:3] {
		if _, res := grdGo(v, t, texts, grdAt(n), cli); res.End.Stage != ingest.RunSucceeded {
			t.Fatalf("run %d came out as %+v", n, res)
		}
	}
	before := grdPermanent(s, t)
	l, res := grdGo(v, t, steps[3], grdAt(3), cli)
	if res.End.Code != string(ingest.CodeGuardStop) || grdCounts(s, t, l.No, "guard") != `[{"code": "mass_loss", "live": 8, "stop": true, "type": "Rack", "closed": 5}]` {
		t.Fatalf("the mass loss came out as %+v: %s", res.End, grdCounts(s, t, l.No, "guard"))
	}
	if after := grdPermanent(s, t); after != before {
		t.Errorf("the stopped run changed what is kept:\n%s\n%s", before, after)
	}
	// the same input again, the mass loss accepted: the KG and the report are the ones of the run that had no guard
	_, res = grdGo(v, t, steps[3], grdAt(3), grdSafeguard(s, t, ingest.CommandLinePolicy, ingest.GuardMassLoss))
	if res.End.Stage != ingest.RunSucceeded || !flwHead(v, t).Equal(flwHead(w, t)) {
		t.Fatalf("the accepted run came out as %+v with %s, and the run with no guard %s", res, flwHashText(flwHead(v, t)), flwHashText(flwHead(w, t)))
	}
	if got, exp := flwReportText(t, res.Report), flwReportText(t, want.Report); got != exp {
		t.Errorf("the report of the accepted run is\n%s\nand of the run with no guard\n%s", got, exp)
	}
}

// [REQ-995]
func TestGrdTheStoreOfTheKGFindsTheRunOfAnApplyByTheNameTheRunnerGivesIt(t *testing.T) {
	e := pgiOpen(t)
	for apply, want := range map[string]string{ingest.ApplyIDOf(42): "42", ingest.ApplyIDOf(0): "0", "run-": "", "run-1x": "", "devload-3": "", "run-1234567890123456789": ""} {
		if got := e.text(t, `SELECT `+pgschema.RunOfApplySQL(`$1::text`)+`::text`, apply); got != want {
			t.Errorf("the apply %q names the run %q, not %q", apply, got, want)
		}
	}
}

// [REQ-995]
func TestGrdTheFirstRunOfANewSourceComputesEverythingAndTheCleaningPutsOutTheMarksThatTheNextRunsDoNotSee(t *testing.T) {
	steps := dfiParitySteps()
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	l, res := grdGo(v, t, steps[0], grdAt(0), nil)
	marks := fmt.Sprintf(`{"first": true, "rules": %d, "marked": [%d], "generation": 1, "set_changed": false, "full_compute": true, "full_receive": true, "rules_changed": false}`,
		ingest.ComputationRules, s.ref.SrcNo)
	if res.End.Stage != ingest.RunSucceeded || grdCounts(s, t, l.No, "marks") != marks || grdCounts(s, t, l.No, "identify,full") != "true" ||
		grdCounts(s, t, l.No, "expand,full") != "true" {
		t.Fatalf("the first run of a new source read %s and computed everything %s", grdCounts(s, t, l.No, "marks"), grdCounts(s, t, l.No, "identify,full"))
	}
	if grdMarks(s, t) != "false false" {
		t.Errorf("the marks after the first run are %s", grdMarks(s, t))
	}
	l, res = grdGo(v, t, steps[1], grdAt(1), nil)
	if res.End.Stage != ingest.RunSucceeded || grdCounts(s, t, l.No, "identify,full") != "" || grdCounts(s, t, l.No, "marks,full_compute") != "false" ||
		flwHashText(flwHead(v, t)) != flwFrozen[1] {
		t.Errorf("the second run computed everything: %s %s", grdCounts(s, t, l.No, "identify,full"), grdCounts(s, t, l.No, "marks"))
	}
	st, err := s.e.st.RunState(s.e.ctx, l.No)
	if err != nil || st.Marks != (ingest.SourceMarks{}) {
		t.Errorf("the state of the second run says the marks %+v: %v", st.Marks, err)
	}
}

// [REQ-995]
func TestGrdARestoreMarksTheSourcesAndTheFirstRunAfterItComputesEverythingAndPutsTheMarksOut(t *testing.T) {
	steps := dfiParitySteps()
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	grdGo(v, t, steps[0], grdAt(0), nil)
	h, err := s.e.pst.Head(s.e.ctx, s.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	grdGo(v, t, steps[1], grdAt(1), nil)
	if _, err := v.app.Restore(s.e.ctx, s.kg.ID, h.ReadableThrough); err != nil {
		t.Fatal(err)
	}
	// the KG is the one of the first run again; the definitions are the ones of the run applied then, so the source is not received whole
	if flwHashText(flwHead(v, t)) != flwFrozen[0] || grdMarks(s, t) != "false true" {
		t.Fatalf("after the restore the KG is %s and the marks %s", flwHashText(flwHead(v, t)), grdMarks(s, t))
	}
	// the run after the restore computes everything, and the cleaning puts the marks out (a link the restore brought back that no reference
	// names is not closed by it: the known limit of ADR-0130, so the KG is not held to the one of the runs with no restore here)
	l, res := grdGo(v, t, steps[2], grdAt(2), nil)
	if res.End.Stage != ingest.RunSucceeded || grdCounts(s, t, l.No, "identify,full") != "true" || grdCounts(s, t, l.No, "expand,full") != "true" ||
		grdCounts(s, t, l.No, "marks,generation") != "2" || grdMarks(s, t) != "false false" {
		t.Errorf("the run after the restore came out as %s, computing everything %s, the marks %s", res.End.Stage, grdCounts(s, t, l.No, "identify,full"), grdMarks(s, t))
	}
	flwHead(v, t) // the KG is what its head says
	// and a computation of everything of that state has no row of difference
	s.e.exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, s.ref.SrcNo)
	if _, again := grdGo(v, t, steps[2], grdAt(2).Add(time.Hour), nil); again.Report.Diff.Rows != 0 {
		t.Errorf("a computation of everything after the run after the restore has %d rows", again.Report.Diff.Rows)
	}
	// a restore to before any run of the new flow: the definitions then are not known, so the source is received whole too
	if _, err := v.app.Restore(s.e.ctx, s.kg.ID, 0); err != nil || grdMarks(s, t) != "true true" {
		t.Errorf("a restore to the start left the marks %s: %v", grdMarks(s, t), err)
	}
}

// [REQ-995] [REQ-993] [REQ-415]
func TestGrdARunWithOtherDefinitionsComputesEverythingAndARestoreToTheRunOfTheFormerOnesReceivesTheSourceWhole(t *testing.T) {
	steps := dfiParitySteps()
	s := rdfNew(t, pgiPlan(t, rclSourceA, rclMappingA))
	v := flwServerOf(s, t, "server-a", nil)
	grdGo(v, t, steps[0], grdAt(0), nil)
	h, err := s.e.pst.Head(s.e.ctx, s.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	// the mapping that retires: another definition set, which the service stops for and which computes everything
	w := flwServerOf(s, t, "server-a", map[int64]*ingest.Plan{s.ref.SrcNo: pgiPlan(t, rclSourceA, dfiMappingRetire)})
	l, res := grdGo(w, t, steps[1], grdAt(1), grdSafeguard(s, t, ingest.ServicePolicy))
	if res.End.Code != string(ingest.CodeGuardStop) || grdCounts(s, t, l.No, "guard") != `[{"code": "definitions_changed", "stop": true}]` {
		t.Fatalf("a run with other definitions came out as %+v: %s", res.End, grdCounts(s, t, l.No, "guard"))
	}
	l, res = grdGo(w, t, steps[1], grdAt(1), grdSafeguard(s, t, ingest.ServicePolicy, ingest.GuardDefinitionsChanged))
	if res.End.Stage != ingest.RunSucceeded || grdCounts(s, t, l.No, "marks,set_changed") != "true" || grdCounts(s, t, l.No, "identify,full") != "true" {
		t.Fatalf("the run with other definitions accepted came out as %+v, computing everything %s", res.End, grdCounts(s, t, l.No, "identify,full"))
	}
	if _, err := w.app.Restore(s.e.ctx, s.kg.ID, h.ReadableThrough); err != nil || grdMarks(s, t) != "true true" {
		t.Errorf("a restore to the run of the former definitions left the marks %s: %v", grdMarks(s, t), err)
	}
}

// [REQ-995] [REQ-415]
func TestGrdASourceReceivedWholeTakesAgainTheRecordsKeptUnderAnotherDeclarationAndTheMarkStaysWhileADatasetIsLeftOut(t *testing.T) {
	texts := dfiParitySteps()[0]
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	grdGo(v, t, texts, grdAt(0), nil)
	// the declaration of the racks is another one now
	s.e.exec(t, `UPDATE source_dataset SET decl_rev = 1 WHERE dataset_no = $1`, s.rdfNo("ds_rk"))
	_, res := grdGo(v, t, texts, grdAt(1), nil)
	if d := res.Report.Datasets[0]; d.Dataset != "ds_rk" || d.Unchanged != 3 || d.Modified != 0 {
		t.Fatalf("a source not received whole compared the racks as %+v", d)
	}
	s.e.exec(t, `UPDATE source_state SET full_receive = true WHERE src_no = $1`, s.ref.SrcNo)
	_, res = grdGo(v, t, texts, grdAt(2), nil)
	rk, sv := res.Report.Datasets[0], res.Report.Datasets[1]
	if rk.Modified != 3 || rk.Unchanged != 0 || sv.Unchanged != 3 || sv.Modified != 0 || grdMarks(s, t) != "false false" {
		t.Errorf("a source received whole compared the racks as %+v and the servers as %+v, the marks %s", rk, sv, grdMarks(s, t))
	}
	if n := s.e.count(t, fmt.Sprintf(`SELECT count(*) FROM %s WHERE dataset_no = $1 AND decl_rev = 1`, pgiTable(s.ref, pgschema.TableRawRecord)), s.rdfNo("ds_rk")); n != 3 {
		t.Errorf("%d racks are kept under the declaration of now", n)
	}
	if flwHashText(flwHead(v, t)) != flwFrozen[0] {
		t.Errorf("the KG of the source received whole is %s", flwHashText(flwHead(v, t)))
	}
	// a dataset left out whole (its header is not the declared one): the source was not received whole, and stays marked
	s.e.exec(t, `UPDATE source_state SET full_receive = true WHERE src_no = $1`, s.ref.SrcNo)
	part := pgiTexts{"ds_rk": texts["ds_rk"], "ds_sv": texts["ds_sv"], "ds_vm": "other\nu1\n"}
	if _, res := grdGo(v, t, part, grdAt(3), nil); res.End.Stage != ingest.RunSucceeded || res.Report.Coverage.Incomplete != 1 || grdMarks(s, t) != "true false" {
		t.Errorf("a run that left a dataset out came out as %s (%+v) with the marks %s", res.End.Stage, res.Report.Coverage, grdMarks(s, t))
	}
}
