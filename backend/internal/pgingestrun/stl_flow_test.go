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

// stlComputeOf does a run of the texts of a source of a KG of several sources up to the end of its computing, with the plans of all.
func stlComputeOf(s *pgingestrig.RdfSetup, t *testing.T, texts pgingestrig.PgiTexts, at time.Time, plans map[int64]*ingest.Plan) ingest.RunLease {
	t.Helper()
	l, _ := pgingestrig.IdnPipeline(s, t, texts, at, 0)
	pgingestrig.RcpExpand(s, t, l, false)
	pgingestrig.RclObjects(s, t, l, plans, at.UTC().Format(time.RFC3339), 0)
	pgingestrig.RclDo(s, t, l, plans, 0)
	isoDo(s, t, l, plans, 0)
	dfiDo(s, t, l, 0, 0)
	return l
}

// stlCleanOf moves a run that computed to settling, applies its graph and cleans it.
func stlCleanOf(s *pgingestrig.RdfSetup, t *testing.T, l ingest.RunLease) ingest.SettleCounts {
	t.Helper()
	stlSettling(s, t, l)
	stlGraph(s, t)
	return stlClean(s, t, l, 2)
}

// [REQ-985]
func TestStlARecordThatOnlyMakesALinkIsUsedAndTheNextRunOfItsSourceDoesNotReadItAgain(t *testing.T) {
	// the second source is first in the order of the sources by its rank, so that its mount is the record used for the link both make
	// (ADR-0153)
	k := pgingestrig.LkoTwo(t, 1, 0, false)
	stlCleanOf(k.A, t, stlComputeOf(k.A, t, pgingestrig.RclTextsA([]string{"RA,RK1"}, []string{"SV7,Zorvane,sn7,RK1,3,on"}, []string{"u1"}), stlAt(0), k.Plans))
	// the mounts of the second source add nothing to the server they find and make the link to the rack: they only make links
	mounts := pgingestrig.RclTextsB([]string{"RA,RK1"}, []string{"M7,Zorvane,sn7,RK1,5"})
	stlCleanOf(k.B, t, stlComputeOf(k.B, t, mounts, stlAt(1), k.Plans))
	if got := stlFate(k.B, t, "ds_mt", "M7"); got != int(pgschema.FateUsed) {
		t.Fatalf("the fate of the record that made the link is %d", got)
	}
	from := k.B.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".record_ref WHERE key = 'M7' AND role = %d AND state = %d AND target_no IS NOT NULL`,
		k.B.Ref.KGNo, pgschema.RefRoleLinkFrom, pgschema.RefResolved))
	if from != 1 {
		t.Fatalf("the record that made the link has %d solved references of it", from)
	}
	// the same captures again: the receiving finds the record the same, and the run does not read it
	l := stlComputeOf(k.B, t, mounts, stlAt(2), k.Plans)
	if got := k.B.E.Text(t, `SELECT string_agg(key || '=' || change_kind, ' ' ORDER BY key) FROM `+pgingestrig.PgiTable(k.B.Ref, pgschema.TableStageRecord)+` WHERE dataset_no = $1`, k.B.RdfNo("ds_mt")); got != fmt.Sprintf("M7=%d", pgschema.ReceiveSame) {
		t.Errorf("the receiving found the record %s", got)
	}
	if rs := k.B.RdfRecords(t); len(pgingestrig.RdfByKey(rs, "ds_mt")) != 0 || len(pgingestrig.RdfByKey(rs, "ds_rkb")) != 0 {
		t.Errorf("the run reads the records of the source again: %+v", rs)
	}
	stlCleanOf(k.B, t, l)
}

// [REQ-986]
func TestStlTheStagedRowsOfAnotherSourceAreNotEmptiedAndItsRunWaitsAtTheGateWhileOneIsCleaned(t *testing.T) {
	k := pgingestrig.RclTwo(t, pgingestrig.RclMappingB)
	la := stlComputeOf(k.A, t, pgingestrig.RclTextsA([]string{"RA,RK1"}, []string{"SV7,Zorvane,sn7,RK1,3,on"}, []string{"u1"}), stlAt(0), k.Plans)
	stlSettling(k.A, t, la)
	stlGraph(k.A, t)
	// the second source receives while the first one's run is settling, and cannot compute: the receiving ends at the gate
	lb := k.B.E.Open(t, k.B.Kg, k.B.Plan.Source.ID, "server-b")
	if _, err := k.B.E.St.Receive(k.B.E.Ctx, lb, ingest.Intake{Reader: pgingestrig.RclTextsB([]string{"RA,RK1"}, []string{"M7,Zorvane,sn7,RK1,5"}), Plan: k.B.Plan}); !pgingestrig.PgiCodeIs(err, ingest.CodeKGGateTaken) {
		t.Fatalf("the run of the other source moved to computing while the KG is cleaned: %v", err)
	}
	stlClean(k.A, t, la, 2)
	if n := k.B.E.Count(t, `SELECT count(*) FROM `+pgingestrig.PgiTable(k.B.Ref, pgschema.TableStageRecord)); n == 0 {
		t.Error("the cleaning emptied what the other source received")
	}
	if err := k.B.E.St.AdvanceRun(k.B.E.Ctx, lb, ingest.RunReceiving, ingest.RunComputing); err != nil {
		t.Errorf("the run of the other source cannot compute after the cleaning: %v %v", err, pgingestrig.ExpList(k.B.E, t, `SELECT run_no || '=' || stage FROM sync_run ORDER BY run_no`))
	}
}

// [REQ-986]
func TestStlADatasetLeftOutWholeKeepsItsRawRecordsAndWaitsAndARunThatChangedNothingIsStillCleaned(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, pgingestrig.RclMappingA))
	steps := stlSteps()
	stlWhole(s, t, steps[0], stlAt(0), 2)
	before := stlDump(s, t, true)
	// the machines are not given: their dataset is left out whole
	part := pgingestrig.PgiTexts{"ds_rk": steps[0]["ds_rk"], "ds_sv": steps[0]["ds_sv"]}
	stlWhole(s, t, part, stlAt(1), 2)
	after := stlDump(s, t, true)
	of := func(lines []string, prefix string) string {
		var out []string
		for _, l := range lines {
			if strings.HasPrefix(l, prefix) {
				out = append(out, l)
			}
		}
		return strings.Join(out, "\n")
	}
	if a, b := of(before["raw"], "ds_vm/"), of(after["raw"], "ds_vm/"); a != b || a == "" {
		t.Errorf("the raw records of the dataset left out:\n%s\n---\n%s", a, b)
	}
	// the run changed nothing of the servers, and the cleaning waits for nothing of the one a rule filters out (ADR-0170) and marks the time
	if waits := of(after["wait"], "ds_sv/SV3/"); waits != "" {
		t.Errorf("the wait of the filtered server after the second run: %s", waits)
	}
	var set []byte
	var at time.Time
	if err := s.E.Admin.QueryRowContext(s.E.Ctx, `SELECT s.applied_definition_set, d.captured_at FROM source_state s JOIN source_dataset d ON d.src_no = s.src_no
		WHERE s.src_no = $1 AND d.dataset_id = 'ds_sv'`, s.Ref.SrcNo).Scan(&set, &at); err != nil {
		t.Fatal(err)
	}
	if len(set) == 0 || !at.Equal(stlAt(1)) {
		t.Errorf("the source keeps the definition set %x and the time %v", set, at)
	}
	if n := s.E.Count(t, `SELECT count(*) FROM source_dataset WHERE src_no = $1 AND dataset_id = 'ds_vm' AND captured_at = $2`, s.Ref.SrcNo, stlAt(1)); n != 0 {
		t.Error("the dataset left out is marked read at the time of the run")
	}
}

// [REQ-984]
func TestStlTheProblemsOfALinkDefinitionKeepANumberBelowZeroAndTheOnesOfAFeedOneOfZeroAndUp(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, pgingestrig.RclMappingA))
	// two records make one link with other attributes (a conflict of the link), one has a cell of the link that gives no value, one finds no
	// rack, one cannot be told (no serial: the receiving's problem of its feed), and two servers want one rack place of a type held to one
	texts := pgingestrig.RclTextsA([]string{"RA,RK1", "RB,RK2"}, []string{"S1,Zorvane,sn1,RK1,1,on", "S1b,Zorvane,sn1,RK1,5,on", "S2,Zorvane,sn2,RK2,front,on",
		"S4,Zorvane,sn4,RK9,4,on", "S6,Zorvane,,RK1,1,on"}, []string{"u1"})
	l := stlCompute(s, t, texts, stlAt(0), false)
	linkKinds := "('" + strings.Join([]string{pgschema.ProblemLinkTarget, pgschema.ProblemLinkAmbiguous, pgschema.ProblemCardinality}, "', '") + "')"
	feedKinds := "('" + strings.Join([]string{pgschema.ProblemMissingIdentity, pgschema.ProblemOrphanValue, pgschema.ProblemMissingName, pgschema.ProblemContextParent}, "', '") + "')"
	wrong := func(table string) string {
		return fmt.Sprintf(`SELECT count(*) FROM "s_%d".%s WHERE (def_no >= 0 AND (kind IN %s OR reason LIKE 'the link %%')) OR (def_no < 0 AND kind IN %s)`, s.Ref.KGNo, table, linkKinds, feedKinds)
	}
	if n := s.E.Count(t, wrong("calc_problem")); n != 0 {
		t.Errorf("%d problems the run computed keep a number of the other kind of definition", n)
	}
	stlCleanOf(s, t, l)
	if n := s.E.Count(t, wrong("record_problem")); n != 0 {
		t.Errorf("%d problems of the records keep a number of the other kind of definition", n)
	}
	got := strings.Join(stlDump(s, t, false)["problem"], " ")
	for _, w := range []string{"ds_sv/S1/-1/source_conflict/", "ds_sv/S2/-1/invalid_value/", "ds_sv/S4/-1/link_target_missing/", "ds_sv/S6/1/missing_identity/"} {
		if !strings.Contains(got, w) {
			t.Errorf("no problem %s in %s", w, got)
		}
	}
}

// [REQ-984] [REQ-986]
func TestStlAfterTheCleaningTheRecordsNotSolvedAreTheStartOfTheNextRunAndNoReferencePointsAtWhatTheKGHasNot(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, pgingestrig.RclMappingA))
	steps := isoSteps()
	notSolved := fmt.Sprintf(`SELECT DISTINCT d.dataset_id || '/' || x.key FROM "s_%d".record_ref x JOIN source_dataset d ON d.dataset_no = x.dataset_no WHERE x.state <> 0 ORDER BY 1`, s.Ref.KGNo)
	dangling := fmt.Sprintf(`SELECT count(*) FROM "s_%[1]d".record_ref x WHERE x.target_no IS NOT NULL AND CASE WHEN x.role = %[2]d
		THEN NOT EXISTS (SELECT 1 FROM "s_%[1]d".link l WHERE l.link_no = x.target_no) ELSE NOT EXISTS (SELECT 1 FROM "s_%[1]d".object o WHERE o.obj_no = x.target_no) END`, s.Ref.KGNo, pgschema.RefRoleLinkFrom)
	seen := 0
	for n, texts := range append(steps, steps[1]) {
		l := stlCompute(s, t, texts, stlAt(n), false)
		if n > 0 {
			// the records the cleaning before left not solved are records of this run, as not solved unless they changed
			var started []string
			for _, r := range s.RdfRecords(t) {
				started = append(started, r.Dataset+"/"+r.Key)
			}
			have := strings.Join(started, " ")
			for _, key := range pgingestrig.ExpList(s.E, t, notSolved) {
				if !strings.Contains(" "+have+" ", " "+key+" ") {
					t.Errorf("run %d: %s is not solved and not a record of the run (%s)", n, key, have)
				}
				seen++
			}
		}
		stlSettling(s, t, l)
		stlGraph(s, t)
		stlClean(s, t, l, 3)
		if d := s.E.Count(t, dangling); d != 0 {
			t.Errorf("run %d: %d references point at what the KG has not: %v", n, d, stlDump(s, t, false)["ref"])
		}
	}
	if seen < 3 {
		t.Fatalf("the case has %d records that are not solved", seen)
	}
}

// stlSteps are the captures of four runs of the first source: a rack, a server that two rows say, a server a rule filters out and two
// machines; then the server's row changes, the key stops repeating and a machine is gone for three runs (13 hours apart), which closes it.
func stlSteps() []pgingestrig.PgiTexts {
	racks := []string{"RA,RK1", "RB,RK2"}
	first := pgingestrig.RclTextsA(racks, []string{"SV1,Zorvane,sn1,RK1,1,on", "SV2,Zorvane,sn2,RK2,3,on", "SV2,Zorvane,sn2,RK2,4,on", "SV3,Zorvane,sn3,RK1,5,off"}, []string{"u1", "u2"})
	later := pgingestrig.RclTextsA(racks, []string{"SV1,Zorvane,sn1,RK1,2,on", "SV2,Zorvane,sn2,RK2,4,on", "SV3,Zorvane,sn3,RK1,5,off"}, []string{"u1"})
	return []pgingestrig.PgiTexts{first, later, later, later}
}

// [REQ-985]
func TestStlTheCleaningLeavesTheRawRecordsTheWaitsAndTheRepeatedKeysTheTestCleaningOfTheComparisonLeft(t *testing.T) {
	a := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, pgingestrig.RclMappingA))
	b := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, pgingestrig.RclMappingA))
	closed, dups, waits := 0, 0, 0
	for n, texts := range stlSteps() {
		l := stlCompute(a, t, texts, stlAt(n), false)
		pgingestrig.RcpApply(a, t)
		isoApplyLinks(a, t)
		a.RdfSettle(t, l)
		counts := stlWhole(b, t, texts, stlAt(n), 2)
		closed += counts.Closed
		got := stlDump(b, t, false)
		stlSame(t, fmt.Sprintf("run %d", n), stlDump(a, t, false), got, "raw", "wait", "dup")
		dups, waits = dups+len(got["dup"]), waits+len(got["wait"])
		if left := stlEmpty(b, t); left != 0 {
			t.Errorf("run %d: %d staged rows are left", n, left)
		}
	}
	if left := b.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".raw_record WHERE key = 'u2'`, b.Ref.KGNo)); closed != 1 || left != 0 {
		t.Errorf("the machine that was gone for three runs: %d closed, %d raw records left", closed, left)
	}
	if dups != 1 || waits < 2 {
		t.Errorf("the case compares %d lines of a repeated key and %d waits", dups, waits)
	}
	if got := stlFate(b, t, "ds_sv", "SV3"); got != int(pgschema.FateFiltered) {
		t.Errorf("the fate of the server a rule filters out is %d", got)
	}
}
