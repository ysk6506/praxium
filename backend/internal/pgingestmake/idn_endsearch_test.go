package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
	"time"
)

// idnfLeaseFor says whether the lease of the run is held by the attempt and runs out more than half a term from now.
func idnfLeaseFor(s *pgingestrig.RdfSetup, t *testing.T, l ingest.RunLease) bool {
	t.Helper()
	return s.E.Count(t, `SELECT count(*) FROM sync_run WHERE run_no = $1 AND attempt = $2 AND lease_until > now() + make_interval(secs => $3::float8)`,
		l.No, l.Attempt, l.Term.Seconds()/2) == 1
}

// idnfLabelRows is how many labels the run holds.
func idnfLabelRows(s *pgingestrig.RdfSetup, t *testing.T) int {
	t.Helper()
	return s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_label`, s.Ref.KGNo))
}

// [REQ-959]
func TestIdnGoReadsAndWritesTheEndOfASearchOnlyWhereTheRunIsAtItAndEachReadExtendsTheLeaseOfTheAttemptThatHoldsIt(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
	l := s.E.Open(t, s.Kg, s.Plan.Source.ID, "server-a")
	if _, err := s.E.St.Receive(s.E.Ctx, l, ingest.Intake{Reader: pgingestrig.IdnServers(idnShuffled(300, 11)...), Plan: s.Plan, Options: ingest.PageOptions{MaxRows: 100}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, l, s.RdfStart(pgingestrig.RdfT0, 100)); err != nil {
		t.Fatal(err)
	}
	start := pgingestrig.IdnStart(s, 100, 1)
	start.Turns = 2
	if err := s.E.St.BeginIdentify(s.E.Ctx, l, start); err != nil {
		t.Fatal(err)
	}
	// where the run is not at the end of a search, Go's read and write are refused and change nothing
	refused := func(when string, lease ingest.RunLease, code kernel.Code) {
		t.Helper()
		before := idnState(s, t) + fmt.Sprint(idnfLabelRows(s, t))
		_, rerr := s.E.St.SettleRead(s.E.Ctx, lease, 0)
		perr := s.E.St.PutSettled(s.E.Ctx, lease, []ingest.SettledPair{{Pid: 1025, Label: 1025}}, ingest.SettleEnd{Last: true})
		if kernel.CodeOf(rerr) != code || kernel.CodeOf(perr) != code {
			t.Errorf("%s: the read %v and the write %v, not %s", when, rerr, perr, code)
		}
		if after := idnState(s, t) + fmt.Sprint(idnfLabelRows(s, t)); after != before {
			t.Errorf("%s: a call that was refused changed what the run holds", when)
		}
	}
	refused("before the rounds", l, ingest.CodeRunStage)
	for {
		place, err := s.E.St.IdentifyPlace(s.E.Ctx, l.No)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case place.Need == ingest.NeedSettle:
		case place.Need == ingest.NeedRebuild:
			// every record of the run was received, so there is no key to make again
			page, err := s.E.St.RebuildPage(s.E.Ctx, l)
			if err != nil || len(page.Rows) != 0 {
				t.Fatalf("%d records to make again: %v", len(page.Rows), err)
			}
			if err := s.E.St.PutRebuilt(s.E.Ctx, l, page.Unit, nil); err != nil {
				t.Fatal(err)
			}
			continue
		case place.Need != ingest.NeedNothing || place.Done():
			t.Fatalf("the run is at %+v, not at the end of a search", place)
		default:
			if err := s.E.St.IdentifyStep(s.E.Ctx, l); err != nil {
				t.Fatal(err)
			}
			continue
		}
		break
	}
	// each page Go reads moves the end of the lease a term on, and the attempt is the same
	pages := 0
	for after := int64(0); ; pages++ {
		s.E.Exec(t, `UPDATE sync_run SET lease_until = now() + interval '1 second' WHERE run_no = $1`, l.No)
		page, err := s.E.St.SettleRead(s.E.Ctx, l, after)
		if err != nil {
			t.Fatal(err)
		}
		if !idnfLeaseFor(s, t, l) {
			t.Errorf("page %d: the read did not extend the lease of the attempt %d", pages, l.Attempt)
		}
		if page.Done {
			break
		}
		after = page.Next
	}
	if pages < 2 {
		t.Fatalf("Go read %d pages: the test is about a read of several", pages+1)
	}
	// a server that lost the run reads and writes nothing, and does not move the lease of the one that took it over
	s.E.Expire(t, l.No)
	l2, err := s.E.St.AcquireRun(s.E.Ctx, l.No, "server-b", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	lease := s.E.Text(t, `SELECT lease_until::text FROM sync_run WHERE run_no = $1`, l.No)
	refused("by the attempt that lost the run", l, ingest.CodeRunLeaseLost)
	if now := s.E.Text(t, `SELECT lease_until::text FROM sync_run WHERE run_no = $1`, l.No); now != lease {
		t.Errorf("the attempt that lost the run moved the lease from %s to %s", lease, now)
	}
	if _, err := ingest.RunIdentify(s.E.Ctx, s.E.St, l2, start, ingest.NewPlanKeys(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan})); err != nil {
		t.Fatal(err)
	}
	if objs := idnObjectsOf(s, t); len(objs) != 1 {
		t.Fatalf("a chain of 300 records is %d objects", len(objs))
	}
	refused("after the run is done", l2, ingest.CodeRunStage)
}

// idnfAmbiguous runs the servers A (sn1, u1) and B (sn2, u2), and then the records given beside them, and gives the counts of the
// second run, what each record of it is bound to and the records that have a problem of identity.
func idnfAmbiguous(t *testing.T, second ...string) (ingest.IdentifyCounts, map[string]string, map[string]bool) {
	t.Helper()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
	first := []string{"A,sn1,Zorvane,u1", "B,sn2,Zorvane,u2"}
	l1, _ := pgingestrig.IdnPipelineWith(s, t, pgingestrig.IdnServers(first...), pgingestrig.RdfT0, pgingestrig.IdnLimits{PageRows: 3, Size: 0, Turns: 0, Rounds: 0, Settle: 0})
	pgingestrig.IdnApply(s, t)
	s.RdfSettle(t, l1)
	_, counts := pgingestrig.IdnPipelineWith(s, t, pgingestrig.IdnServers(append(first, second...)...), pgingestrig.RdfT0.Add(time.Hour), pgingestrig.IdnLimits{PageRows: 4, Size: 7, Turns: 0, Rounds: 0, Settle: 0})
	bound := map[string]string{}
	for _, b := range pgingestrig.IdnBounds(s, t) {
		bound[b.Key] = b.Ref
	}
	k := s.Ref.KGNo
	rows, err := s.E.Admin.QueryContext(s.E.Ctx, fmt.Sprintf(`SELECT c.key FROM "s_%d".calc_problem p JOIN "s_%d".calc_record c ON c.rid = p.rid WHERE p.kind = 'identity_conflict'`, k, k))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	conflicts := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		conflicts[key] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return counts, bound, conflicts
}

// [REQ-882] [REQ-642]
func TestIdnARecordOfAGroupOfSeveralObjectsWhoseKeyThePairsOfTwoObjectsHaveIsNotBoundToEitherAndIsAConflict(t *testing.T) {
	// Q is A (its serial), R is B (its serial), and P has a new serial and the uuid PH that Q and R have: the key PH is of two objects
	counts, bound, conflicts := idnfAmbiguous(t, "Q,sn1,Zorvane,PH", "R,sn2,Zorvane,PH", "P,snP,Zorvane,PH")
	if bound["Q"] == "" || bound["R"] == "" || bound["Q"] == bound["R"] {
		t.Fatalf("Q and R are %q and %q", bound["Q"], bound["R"])
	}
	if bound["P"] != "" || counts.Unresolved != 1 || !conflicts["P"] {
		t.Errorf("P is %q (%+v, conflicts %v): a key of two objects tells none", bound["P"], counts, conflicts)
	}
}

// [REQ-882]
func TestIdnARecordOfAGroupOfSeveralObjectsWhoseKeysAreEachOfOneObjectButOfTwoIsNotBoundToEither(t *testing.T) {
	// Q is A (its serial) and R is B (its uuid); P shares its serial with R and its uuid PH with Q: each key is of one object, and the two
	// are two
	counts, bound, conflicts := idnfAmbiguous(t, "Q,sn1,Zorvane,PH", "R,snP,Zorvane,u2", "P,snP,Zorvane,PH")
	if bound["Q"] == "" || bound["R"] == "" || bound["Q"] == bound["R"] {
		t.Fatalf("Q and R are %q and %q", bound["Q"], bound["R"])
	}
	if bound["P"] != "" || counts.Unresolved != 1 || !conflicts["P"] {
		t.Errorf("P is %q (%+v, conflicts %v): keys of two objects tell none", bound["P"], counts, conflicts)
	}
}
