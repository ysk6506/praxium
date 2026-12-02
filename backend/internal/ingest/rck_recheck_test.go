package ingest

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The problems of the definitions made again (ADR-0146): what Go makes of the cells of a record it reads again, and when. Every helper here
// starts with rck, so that none meets a name of another test file of this folder; they declare no method.

const rckSourceJSON = `{"id":"src_rck","name":"rck","adapter":"file","datasets":[
 {"id":"ds_sv","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"mfr"},{"name":"serial"},{"name":"status"}]},
 {"id":"ds_pw","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"mfr"},{"name":"serial"},{"name":"role"}]},
 {"id":"ds_rk","parser":"csv","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"tag"}]}]}`

const rckMappingJSON = `{"refinements":[{"id":"r_sv","input":"ds_sv","ops":[{"op":"replace","column":"status","function":"map","map":{"run":"on"}}]}],
"feeds":[
 {"id":"f_rk","dataset":"ds_rk","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag","column":"tag"}],
  "identity":[{"components":[{"property":"asset_tag","column":"tag"}],"priority":1}]},
 {"id":"f_sv","dataset":"r_sv","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"power_state","column":"status"}],
  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_pw","dataset":"ds_pw","object_type":"PhysicalServer","basis":"observed","attributes":[{"attribute":"role","column":"role"}],
  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`

func rckPlan(t *testing.T) *Plan {
	t.Helper()
	plan, err := sxCompile(t, rckSourceJSON, rckMappingJSON, true)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// rckFeedNo is the number of the feed of the id in the plan.
func rckFeedNo(t *testing.T, plan *Plan, id string) int {
	t.Helper()
	for _, fp := range plan.feeds {
		if fp.feed.ID == id {
			return fp.index
		}
	}
	t.Fatalf("no feed %s", id)
	return -1
}

// [REQ-995] [REQ-984]
func TestRckTheKeysMadeAgainOfARecordCarryTheProblemsTheReceivingFindsOfTheSameCells(t *testing.T) {
	plan := rckPlan(t)
	keys := NewPlanKeys(map[int64]*Plan{7: plan})
	cases := []struct {
		dataset string
		row     RebuildRow
		want    []RebuiltProblem
	}{
		// a state the map has not: the server is made without it, a problem of the feed that makes it
		{"ds_sv", RebuildRow{Rid: 1, SrcNo: 7, Dataset: "ds_sv", Key: "SV2", Fields: []string{"SV2", "Zorvane", "sn2", "maint"}},
			[]RebuiltProblem{{Feed: rckFeedNo(t, plan, "f_sv"), Kind: ProblemInvalidValue, Field: "status"}}},
		// a rack with no tag forms no key
		{"ds_rk", RebuildRow{Rid: 2, SrcNo: 7, Dataset: "ds_rk", Key: "R2", Fields: []string{"R2", ""}},
			[]RebuiltProblem{{Feed: rckFeedNo(t, plan, "f_rk"), Kind: ProblemMissingIdentity, Field: "tag"}}},
		// a role the model has not, of a feed that only attaches values: the receiving does not tell it (the fourth step does)
		{"ds_pw", RebuildRow{Rid: 3, SrcNo: 7, Dataset: "ds_pw", Key: "P2", Fields: []string{"P2", "Zorvane", "sn2", "db"}}, nil},
		// a record with nothing wrong
		{"ds_sv", RebuildRow{Rid: 4, SrcNo: 7, Dataset: "ds_sv", Key: "SV1", Fields: []string{"SV1", "Zorvane", "sn1", "run"}}, nil},
	}
	for _, c := range cases {
		out, err := keys.Rebuild(7, c.dataset, []RebuildRow{c.row})
		if err != nil || len(out) != 1 || len(out[0].Problems) != len(c.want) {
			t.Fatalf("%s: %+v %v", c.row.Key, out, err)
		}
		pr, err := NewPreparer(plan, c.dataset)
		if err != nil {
			t.Fatal(err)
		}
		row, err := pr.rowOf(c.row.Key, c.row.Fields)
		if err != nil {
			t.Fatal(err)
		}
		sp, err := pr.Prepare(Page{Dataset: c.dataset, Rows: []Row{row}})
		if err != nil || len(sp.Problems) != len(c.want) {
			t.Fatalf("%s: the receiving found %+v (%v)", c.row.Key, sp.Problems, err)
		}
		for i, p := range out[0].Problems {
			w, got := c.want[i], sp.Problems[i]
			if p.Feed != w.Feed || p.Kind != w.Kind || p.Field != w.Field || p.Reason == "" || p.Kind != got.Kind || p.Field != got.Field || p.Reason != got.Reason {
				t.Errorf("%s: made again %+v, want %+v, and the receiving found %+v", c.row.Key, p, w, got)
			}
		}
	}
}

// [REQ-995]
func TestRckTheProblemsOfTheDefinitionsAreMadeAgainOnlyWhenTheDefinitionsChangedAndWithAnIdentificationOfEverything(t *testing.T) {
	for _, c := range []struct {
		m       SourceMarks
		recheck bool
	}{{SourceMarks{}, false}, {SourceMarks{FullCompute: true}, false}, {SourceMarks{First: true, FullReceive: true}, false}, {SourceMarks{SetChanged: true}, true}} {
		if c.m.Recheck() != c.recheck {
			t.Errorf("the marks %+v say to make the problems again: %v", c.m, c.m.Recheck())
		}
	}
	if err := (IdentifyStart{Recheck: true}).Validate(); err == nil {
		t.Error("the problems are made again by an identification that is not of everything")
	}
	if err := (IdentifyStart{Recheck: true, Full: true}).Validate(); err != nil {
		t.Error(err)
	}
}

// [REQ-995] [REQ-984]
func TestRckAWrongCellOfAFeedThatOnlyAttachesValuesIsToldOfARecordReadAgainOnlyForTheSourceWhoseProblemsAreMadeAgain(t *testing.T) {
	plan := rckPlan(t)
	var typeNo int
	for _, f := range plan.IdentifyFeeds(7) {
		if f.Feed == rckFeedNo(t, plan, "f_sv") {
			typeNo = f.TypeNo
		}
	}
	server := RecomputeLine{Rid: 1, Why: 1, SrcNo: 7, DatasetNo: 1, Dataset: "ds_sv", Key: "SV2", Fields: []string{"SV2", "Zorvane", "sn2", "run"}, OpenedSeq: 1, Feed: rckFeedNo(t, plan, "f_sv")}
	role := RecomputeLine{Rid: 2, SrcNo: 7, DatasetNo: 2, Dataset: "ds_pw", Key: "P2", Fields: []string{"P2", "Zorvane", "sn2", "db"}, OpenedSeq: 1, Feed: rckFeedNo(t, plan, "f_pw")}
	for _, c := range []struct {
		recheck int64
		why     int16
		told    bool
	}{
		{0, 1, false}, {7, 1, true}, {7, 7, true}, {8, 1, false}, {7, 2, false}, {0, 4, true}, {0, 0, true},
	} {
		start := RecomputeStart{Seen: rcpSeenAt, Schemes: plan.SchemeNumbers(), Recheck: c.recheck}
		comp := NewObjectComputer(map[int64]*Plan{7: plan}, graph.NewContentHasher(sxRegistry(t), graph.NewTestKeyProvider("rck"), graph.KGID{}), start)
		ln := role
		ln.Why = c.why
		out, err := comp.Make(RecomputePage{Unit: 1, Through: 1, Last: true, Objects: []RecomputeObject{{ObjNo: 1, Ref: "obj-1", TypeNo: typeNo, Name: "SV2",
			Lines: []RecomputeLine{server, ln}}}})
		if err != nil {
			t.Fatal(err)
		}
		told := 0
		for _, p := range out.Problems {
			if p.Kind == ProblemInvalidValue && p.Key == "P2" && p.Field == "role" {
				told++
			}
		}
		if (told == 1) != c.told || told > 1 {
			t.Errorf("source %d made again, a record read for %d: the wrong role is told %d times", c.recheck, c.why, told)
		}
	}
}
