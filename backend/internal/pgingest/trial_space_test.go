package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// trsFingerprint is what the KG and the shared record hold, table by table: the number of rows and a hash of their text. The trial's own record (trial_ingest)
// is not in it.
func trsFingerprint(t *testing.T, s *rdfSetup) map[string]string {
	t.Helper()
	out := map[string]string{}
	rows, err := s.e.admin.QueryContext(s.e.ctx, `SELECT n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p') AND (n.nspname = $1 OR n.nspname = current_schema()) AND c.relname <> 'trial_ingest' AND NOT c.relispartition ORDER BY 1, 2`, fmt.Sprintf("s_%d", s.ref.KGNo))
	if err != nil {
		t.Fatal(err)
	}
	var names [][2]string
	for rows.Next() {
		var n, r string
		if err := rows.Scan(&n, &r); err != nil {
			t.Fatal(err)
		}
		names = append(names, [2]string{n, r})
	}
	_ = rows.Close()
	for _, n := range names {
		var cnt int
		var sum string
		q := fmt.Sprintf(`SELECT count(*), md5(coalesce(string_agg(x::text, '|' ORDER BY x::text), '')) FROM "%s"."%s" x`, n[0], n[1])
		if err := s.e.admin.QueryRowContext(s.e.ctx, q).Scan(&cnt, &sum); err != nil {
			t.Fatalf("%s.%s: %v", n[0], n[1], err)
		}
		out[n[0]+"."+n[1]] = fmt.Sprintf("%d/%s", cnt, sum)
	}
	return out
}

// trsOpen makes the space of a trial of the plan's source in the KG of the setup.
func trsOpen(t *testing.T, s *rdfSetup, plan *ingest.Plan) (*Store, SourceRef) {
	t.Helper()
	row, err := s.e.st.OpenTrial(s.e.ctx, TrialOpen{KG: s.kg.ID.String(), Source: plan.Source.ID, CreatedBy: "u-editor", Owner: "owner-a", Read: "full",
		Candidate: json.RawMessage(`{}`), Limits: json.RawMessage(`{}`), Now: rdfT0, Keep: time.Hour, MaxConcurrent: 2})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := s.e.st.BuildTrialSpace(s.e.ctx, row.No, s.kg.ID, plan.Source.ID, pgiDatasets(plan), []int{90})
	if err != nil {
		t.Fatal(err)
	}
	return s.e.st.ForTrial(row.No), ref
}

// trsFlow runs the flow of a run of the plan's source in the space of a trial, over the texts, as a run that is applied after its confirmation: it waits for the
// person when its difference is computed and writes nothing outside its own tables.
func trsFlow(t *testing.T, s *rdfSetup, v *flwServer, ts *Store, plan *ingest.Plan, texts pgiTexts) (ingest.FlowResult, ingest.RunLease) {
	t.Helper()
	lease, err := ts.OpenRun(s.e.ctx, ingest.RunOpen{KG: s.kg.ID, Source: plan.Source.ID, Owner: "trial", Term: time.Minute, DefinitionSet: v.plans.DefinitionSet(), ApplyMode: ingest.ApplyAfterConfirmation})
	if err != nil {
		t.Fatal(err)
	}
	v.clock.Set(flwSecond)
	f := &ingest.Flow{Store: ts, Graph: v.graph, KG: v.app, Keys: graph.NewTestKeyProvider("rcp"), Plans: v.plans, Reader: texts, Pages: ingest.PageOptions{MaxRows: 2}, Sizes: v.sizes,
		Clock: v.clock, Guard: v.guard, Wait: ingest.FlowWait{Sleep: func(context.Context, time.Duration) error { return nil }}}
	res, err := f.Run(s.e.ctx, lease, nil)
	if err != nil {
		t.Fatalf("the flow of the trial: %v", err)
	}
	return res, lease
}

// trsRun is trsOpen and trsFlow for the source of the setup.
func trsRun(t *testing.T, s *rdfSetup, v *flwServer, texts pgiTexts) (ingest.FlowResult, ingest.RunLease, *Store) {
	t.Helper()
	ts, _ := trsOpen(t, s, s.plan)
	res, lease := trsFlow(t, s, v, ts, s.plan, texts)
	return res, lease, ts
}

// [REQ-1518] [REQ-1630]
// A trial runs the flow of a run in a space of its own: it ends where a run waits for its review, with the difference a run would apply, and the KG, the
// record of runs and the source's state are as they were.
func TestTrsATrialRunsTheFlowOfARunAndLeavesTheKGAndTheRecordOfRunsAsTheyWere(t *testing.T) {
	s, v := flwBefore(t)
	before := trsFingerprint(t, s)
	res, lease, ts := trsRun(t, s, v, dfiParitySteps()[1])
	if res.Left != ingest.LeftAwaiting {
		t.Fatalf("the trial ended at %+v, not waiting for its review", res)
	}
	totals, err := ts.RunTotals(s.e.ctx, lease.No)
	if err != nil {
		t.Fatal(err)
	}
	if totals.Diff.Rows == 0 || totals.Diff.Of(ingest.DiffLink, ingest.DiffRetired) == 0 {
		t.Errorf("the second capture changes the KG, and the difference of the trial shows nothing: %+v", totals.Diff)
	}
	digest, err := ts.ReviewDigest(s.e.ctx, lease.No)
	if err != nil || digest == "" {
		t.Errorf("the digest of the difference: %q %v", digest, err)
	}
	// the tables of the KG are read through views that refuse a write, and nothing of the trial is a run another server can take over
	sp := ts.space(s.ref.KGNo)
	for _, stmt := range []string{"DELETE FROM " + sp.Ref(pgschema.TableObject), "UPDATE " + sp.Ref(pgschema.TableLink) + " SET ref = ref",
		"INSERT INTO " + sp.Ref(pgschema.TableRecordWait) + " (src_no, dataset_no, key, kind, runs, first_at) VALUES (1, 1, 'k', 1, 1, now())"} {
		err := ts.tx(s.e.ctx, roleApplier, func(tx *sql.Tx) error { _, err := tx.ExecContext(s.e.ctx, stmt); return err })
		if err == nil || !strings.Contains(err.Error(), "only reads the tables of a KG") {
			t.Errorf("%s: %v", stmt, err)
		}
	}
	if nos, err := s.e.st.RunsToTakeOver(s.e.ctx, "another-server"); err != nil || len(nos) != 0 {
		t.Errorf("a server that starts finds runs to take over: %v %v", nos, err)
	}
	if nos, err := s.e.st.ReviewsOlderThan(s.e.ctx, 0); err != nil || len(nos) != 0 {
		t.Errorf("a run that waits for its review is found by the shared record: %v %v", nos, err)
	}
	if _, err := s.e.st.ReadRun(s.e.ctx, lease.No); err == nil {
		t.Errorf("the run of the trial is in the shared record")
	}
	var typeRows int
	if err := ts.tx(s.e.ctx, roleApplier, func(tx *sql.Tx) error {
		return tx.QueryRowContext(s.e.ctx, "SELECT count(*) FROM "+sp.Ref(pgschema.TypeTable(90))).Scan(&typeRows)
	}); err != nil || typeRows != 0 {
		t.Errorf("a type the KG does not have is read as a table without objects: %d %v", typeRows, err)
	}
	after := trsFingerprint(t, s)
	for k, b := range before {
		if after[k] != b {
			t.Errorf("%s changed: %s -> %s", k, b, after[k])
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok && !strings.Contains(k, "trial_") {
			t.Errorf("%s was made", k)
		}
	}
}

// [REQ-1515] [REQ-1520]
// A trial runs while a run of the KG holds its gate, and a run is not held by a trial: the record of runs of each is its own.
func TestTrsATrialRunsWhileARunOfTheKGHoldsItsGateAndLeavesThatRunAsItWas(t *testing.T) {
	k := rclTwo(t, rclMappingB)
	other, err := k.b.e.st.OpenRun(k.b.e.ctx, ingest.RunOpen{KG: k.b.kg.ID, Source: k.b.plan.Source.ID, Owner: "server-x", Term: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if err := k.b.e.st.AdvanceRun(k.b.e.ctx, other, ingest.RunReceiving, ingest.RunComputing); err != nil {
		t.Fatal(err)
	}
	v := flwServerOf(k.a, t, "trial", k.plans)
	ts, _ := trsOpen(t, k.a, k.a.plan)
	res, _ := trsFlow(t, k.a, v, ts, k.a.plan, rclTextsA([]string{"RA,RK1"}, []string{"SV7,Zorvane,sn7,RK1,3,on"}, []string{"u1"}))
	if res.Left != ingest.LeftAwaiting {
		t.Errorf("the trial of a source whose KG a run holds the gate of came out as %+v", res)
	}
	if st := flwStage(k.a, t, other.No); st != ingest.RunComputing {
		t.Errorf("the run that held the gate is %s now", st)
	}
	if runs, err := k.a.e.st.ListRuns(k.a.e.ctx, ingest.RunFilter{KG: k.a.kg.ID, Limit: 10}); err != nil || len(runs) != 1 || runs[0].No != other.No {
		t.Errorf("the runs of the KG are the one that held the gate alone: %v %v", runs, err)
	}
}

// [REQ-1515] [REQ-1520] [REQ-1940]
// A trial of a source the KG does not have yet reads it as a source with no record, in tables of the trial alone.
func TestTrsATrialOfASourceTheKGDoesNotHaveYetComputesItAsANewOneAndLeavesTheKGAlone(t *testing.T) {
	s, _ := flwBefore(t)
	planB := pgiPlan(t, rclSourceB, rclMappingBOwn)
	before := trsFingerprint(t, s)
	ts, ref := trsOpen(t, s, planB)
	if ref.SrcNo == s.ref.SrcNo || len(ref.Datasets) == 0 {
		t.Fatalf("the source of the trial: %+v", ref)
	}
	v := flwServerOf(s, t, "trial", map[int64]*ingest.Plan{s.ref.SrcNo: s.plan, ref.SrcNo: planB})
	res, lease := trsFlow(t, s, v, ts, planB, rclTextsB([]string{"RZ,RK9"}, []string{"M9,Zorvane,sn9,RK9,7"}))
	if res.Left != ingest.LeftAwaiting {
		t.Fatalf("the trial of a new source came out as %+v", res)
	}
	if totals, err := ts.RunTotals(s.e.ctx, lease.No); err != nil || totals.Diff.Rows == 0 {
		t.Errorf("a new source adds to the KG, and the difference shows nothing: %+v %v", totals.Diff, err)
	}
	after := trsFingerprint(t, s) // once: it reads every table of the KG, and a read for each table would read them all again for each
	for k, b := range before {
		if got := after[k]; got != b {
			t.Errorf("%s changed: %s -> %s", k, b, got)
		}
	}
}

// [REQ-1610] [REQ-1612] [REQ-1518] [REQ-1940]
// A trial of a computation of everything closes the links and the objects of its source that no record stands under, as a run does (TD-0020): the rule
// reads the KG through the views of the trial and writes in its own tables, so the difference shows the closings and the KG is as it was.
func TestTrsATrialOfAComputationOfEverythingClosesWhatNoRecordStandsUnderAsARunDoesAndLeavesTheKGAlone(t *testing.T) {
	s, _ := rstSetup(t)
	v := flwServerOf(s, t, "trial", nil)
	kg := s.ref.KGNo
	// what a restore leaves: the references of the records to the links are gone, and the source is computed whole by its next run
	s.e.exec(t, fmt.Sprintf(`DELETE FROM "s_%d".record_ref WHERE role = 2`, kg))
	s.e.exec(t, fmt.Sprintf(`UPDATE %s SET full_compute = true`, pgschema.TableSourceState))
	before := trsFingerprint(t, s)
	// every server is said to be in the second rack now
	texts := rclTextsA([]string{"RA,RK1", "RB,RK2", "RC,RK3"}, []string{"SV1,Zorvane,sn1,RK2,1,on", "SV2,Zorvane,sn2,RK2,2,on", "SV3,Zorvane,sn3,RK2,3,on"}, nil)
	res, lease, ts := trsRun(t, s, v, texts)
	if res.Left != ingest.LeftAwaiting {
		t.Fatalf("the trial ended at %+v, not waiting for its review", res)
	}
	totals, err := ts.RunTotals(s.e.ctx, lease.No)
	if err != nil {
		t.Fatal(err)
	}
	if totals.Diff.Of(ingest.DiffLink, ingest.DiffRetired) == 0 {
		t.Errorf("the links no record stands under are not closed by the trial: %+v", totals.Diff)
	}
	after := trsFingerprint(t, s) // once: it reads every table of the KG, and a read for each table would read them all again for each
	for k, b := range before {
		if got := after[k]; got != b {
			t.Errorf("%s changed: %s -> %s", k, b, got)
		}
	}
}

// trsGuard is the safeguards of the service, which count the live objects of the KG through the store of the trial.
func trsGuard(t *testing.T, ts *Store) ingest.Guard {
	t.Helper()
	policy, err := ingest.ServicePolicy(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &ingest.Safeguard{Policy: policy, Live: ts}
}

// [REQ-1401] [REQ-1518]
// A trial has the safeguards judge its difference as they judge a run: a source with a dataset that is only read for the values of its children (collect false)
// passes with the datasets it has read whole, and one dataset not given is the one that is left out, the helper not counted among the datasets.
func TestTrsATrialJudgesASourceWithAHelperDatasetAsARunDoesAndCountsNoHelperLeftOut(t *testing.T) {
	s, v := flwBefore(t)
	off := false
	s.plan.Source.Datasets = append(slices.Clone(s.plan.Source.Datasets), ingest.Dataset{ID: "ds_ids", Collect: &off})
	texts := dfiParitySteps()[1]

	ts, _ := trsOpen(t, s, s.plan)
	v.guard = trsGuard(t, ts)
	res, lease := trsFlow(t, s, v, ts, s.plan, texts)
	if res.Left != ingest.LeftAwaiting {
		t.Fatalf("the trial came out as %+v", res)
	}
	totals, err := ts.RunTotals(s.e.ctx, lease.No)
	if err != nil {
		t.Fatal(err)
	}
	if len(totals.Guard) != 0 {
		t.Errorf("the safeguards found a reason in a source whose datasets were all read whole (the helper is not one left out): %+v", totals.Guard)
	}
	if _, err := s.e.st.EndTrial(s.e.ctx, trialNoOf(ts), TrialSucceeded, nil, nil, rdfT0); err != nil {
		t.Fatal(err)
	}

	// the same trial with a dataset the source does not give: the safeguards find it, and count the datasets of the source without the helper
	without := pgiTexts{}
	for id, text := range texts {
		if id != "ds_vm" {
			without[id] = text
		}
	}
	ts, _ = trsOpen(t, s, s.plan)
	v.guard = trsGuard(t, ts)
	res, lease = trsFlow(t, s, v, ts, s.plan, without)
	if res.Left != ingest.LeftAwaiting {
		t.Fatalf("the trial with a dataset left out came out as %+v", res)
	}
	if totals, err = ts.RunTotals(s.e.ctx, lease.No); err != nil {
		t.Fatal(err)
	}
	if len(totals.Guard) != 1 || totals.Guard[0].Code != ingest.GuardIncomplete || totals.Guard[0].Datasets != 3 || totals.Guard[0].LeftOut != 1 {
		t.Errorf("the reasons of the trial with a dataset left out: %+v", totals.Guard)
	}
}

// trialNoOf is the number of the trial a store of a trial is of.
func trialNoOf(ts *Store) int64 {
	no, _ := strconv.ParseInt(strings.TrimPrefix(ts.ledger, "trial_"), 10, 64)
	return no
}
