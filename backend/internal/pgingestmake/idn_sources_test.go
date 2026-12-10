package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"testing"
)

const idnOtherSource = `{"id":"src_other","name":"other","adapter":"file","datasets":[
 {"id":"ds_b","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"}]}]}`

// the feed of the other source only finds the servers there are: its feed 0 does not make objects, while feed 0 of the source of the run does
const idnOtherMapping = `{"feeds":[
 {"id":"f_b","dataset":"ds_b","object_type":"PhysicalServer","creates_objects":false,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`

// idnWithOtherSource gives the KG a second source that has one record whose references are not solved, and receives and compares one
// run of the first source whose rows are given.
func idnWithOtherSource(t *testing.T, rows ...string) (*pgingestrig.RdfSetup, pgingest.SourceRef, *ingest.Plan, ingest.RunLease) {
	t.Helper()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
	other := pgingestrig.PgiPlan(t, idnOtherSource, idnOtherMapping)
	ref := s.E.Attach(t, s.Kg, other)
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO %s (src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate) VALUES ($1, $2, 'B1', $3, $4, 0, 1, 0)`, pgingestrig.PgiTable(ref, pgschema.TableRawRecord)),
		ref.SrcNo, ref.Datasets["ds_b"], pgingestrig.RdfHash("B1"), pgingest.TextArray([]string{"B1", "snB", "Zorvane"}))
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, state) VALUES ($1, $2, 'B1', 1, 0, 0, %d)`, s.Ref.KGNo, pgschema.RefUnresolved),
		ref.SrcNo, ref.Datasets["ds_b"])
	return s, ref, other, idnReceived(s, t, pgingestrig.IdnServers(rows...), 0)
}

// [REQ-880] [REQ-884]
func TestIdnAnUnresolvedRecordOfASourceThatHasNoPlanInTheRunIsLeftAloneAndCountedAndDoesNotStopTheRunOfAnotherSource(t *testing.T) {
	s, _, _, l := idnWithOtherSource(t, "A,sn1,Zorvane,u1")
	keys := ingest.NewPlanKeys(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan})
	counts, err := ingest.RunIdentify(s.E.Ctx, s.E.St, l, pgingestrig.IdnStart(s, 0, 0), keys)
	if err != nil {
		t.Fatal(err)
	}
	if counts.NewObjects != 1 || counts.Seeded != 0 || counts.Left != 1 || counts.Unresolved != 0 {
		t.Errorf("%+v", counts)
	}
	if n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_record WHERE key = 'B1'`, s.Ref.KGNo)); n != 0 {
		t.Errorf("a record of a source that has no plan is in the run %d times", n)
	}
}

// [REQ-880] [REQ-884] [REQ-645] [REQ-638]
func TestIdnAnUnresolvedRecordOfAnotherSourceIsIdentifiedByTheFeedsOfItsOwnSourceAndFindsTheObjectOfThisRun(t *testing.T) {
	// B1 gives the key of a server of this run, and its feed only finds: it is bound to that object and makes none
	s, ref, other, l := idnWithOtherSource(t, "A,snB,Zorvane,u1")
	plans := map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan, ref.SrcNo: other}
	start := pgingestrig.IdnStart(s, 0, 0)
	start.Feeds = ingest.IdentifyFeedsOf(plans)
	counts, err := ingest.RunIdentify(s.E.Ctx, s.E.St, l, start, ingest.NewPlanKeys(plans))
	if err != nil {
		t.Fatal(err)
	}
	if counts.NewObjects != 1 || counts.Seeded != 1 || counts.Rebuilt != 1 || counts.Left != 0 || counts.Unresolved != 0 {
		t.Fatalf("%+v", counts)
	}
	bs := pgingestrig.IdnBounds(s, t)
	if len(bs) != 2 || idnRefOf(bs, "ds_s", "A") == "" || idnRefOf(bs, "ds_s", "A") != idnRefOf(bs, "ds_b", "B1") {
		t.Errorf("%+v", bs)
	}
}

// [REQ-880] [REQ-884] [REQ-643]
func TestIdnAnUnresolvedRecordOfAnotherSourceWhoseFeedMakesNoObjectAndFindsNoneStaysUnresolvedWhileTheFeedOfThisSourceThatMakesObjectsDoesNotRead(t *testing.T) {
	s, ref, other, l := idnWithOtherSource(t, "A,sn1,Zorvane,u1")
	plans := map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan, ref.SrcNo: other}
	start := pgingestrig.IdnStart(s, 0, 0)
	start.Feeds = ingest.IdentifyFeedsOf(plans)
	counts, err := ingest.RunIdentify(s.E.Ctx, s.E.St, l, start, ingest.NewPlanKeys(plans))
	if err != nil {
		t.Fatal(err)
	}
	// the feed 0 of the other source makes no object, as the feed 0 of this one does: B1 is read by its own feed
	if counts.NewObjects != 1 || counts.Unresolved != 1 {
		t.Fatalf("%+v", counts)
	}
	if n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_problem p JOIN "s_%d".calc_record c ON c.rid = p.rid WHERE c.key = 'B1' AND p.kind = '%s'`,
		s.Ref.KGNo, s.Ref.KGNo, pgschema.ProblemOrphanValue)); n != 1 {
		t.Errorf("B1 has %d problems that no object has its identity", n)
	}
}

// [REQ-880]
func TestIdnTheFeedsOfTheIdentificationAreNamedBySourceAndNumberAndTheRunsOwnSourceMustHaveSome(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
	l := idnReceived(s, t, pgingestrig.IdnServers("A,sn1,Zorvane,u1"), 0)
	none := pgingestrig.IdnStart(s, 0, 0)
	none.Feeds = nil
	if err := s.E.St.BeginIdentify(s.E.Ctx, l, none); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a run given no feed of its own source: %v", err)
	}
	other := pgingestrig.IdnStart(s, 0, 0)
	for i := range other.Feeds {
		other.Feeds[i].SrcNo += 100
	}
	if err := s.E.St.BeginIdentify(s.E.Ctx, l, other); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a run given the feeds of another source only: %v", err)
	}
	if p, err := s.E.St.IdentifyPlace(s.E.Ctx, l.No); err != nil || p.Begun {
		t.Errorf("a begin that is refused begins the identification: %+v %v", p, err)
	}
}
