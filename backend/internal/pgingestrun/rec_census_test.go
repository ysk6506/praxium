package pgingestrun

import (
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
	"time"
)

const recSource = `{"id":"src_rec","name":"rec","adapter":"file","datasets":[
 {"id":"ds_r","parser":"csv","natural_key":["rack"],"columns":[{"name":"rack"},{"name":"tag"},{"name":"label"}]},
 {"id":"ds_x","parser":"csv","natural_key":["id"],"columns":[{"name":"id"},{"name":"val"}]}]}`

const recMapping = `{"refinements":[{"id":"r_f","input":"ds_r","ops":[{"op":"filter","column":"label","not_empty":true}]}],
 "feeds":[{"id":"f_rack","dataset":"r_f","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"label"},{"attribute":"asset_tag","column":"tag"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"tag"}],"priority":1}]}]}`

func recFates(t *testing.T, res ingest.FlowResult, dataset string) *ingest.ReportFates {
	t.Helper()
	for _, d := range res.Report.Datasets {
		if d.Dataset == dataset {
			if d.Fates == nil {
				t.Fatalf("%s has no census: %+v", dataset, d)
			}
			return d.Fates
		}
	}
	t.Fatalf("%s is not in the report: %+v", dataset, res.Report.Datasets)
	return nil
}

// [REQ-117]
// [REQ-480]
// Every record of a run ends as used, filtered, a problem or unused, and the four add up to the records it received; the report says so without a warning.
func TestRecEveryRecordOfARunEndsInOneOfFourAndTheFourAddUp(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, recSource, recMapping))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	texts := pgingestrig.PgiTexts{
		"ds_r": "rack,tag,label\nk1,T1,L1\nk2,T2,\nk3,,L3\nk4,T4,L4\nk4,T4,L4 again\n",
		"ds_x": "id,val\nx1,a\nx2,b\nx3,c\n",
	}
	res := pgingestrig.FlwWhole(v, t, texts, pgingestrig.RdfT0)
	r := recFates(t, res, "ds_r")
	// k1 and k4 make objects (k4 twice: the later row is the record, the earlier is a duplicate), k2 is filtered by the rule, k3 has no key
	if *r != (ingest.ReportFates{Used: 3, Filtered: 1, Problem: 1}) {
		t.Fatalf("%+v", r)
	}
	if x := recFates(t, res, "ds_x"); *x != (ingest.ReportFates{Unused: 3}) {
		t.Fatalf("the rows of a dataset no feed reads are unused: %+v", x)
	}
	for _, d := range res.Report.Datasets {
		if d.Fates == nil || d.Fates.Total() != d.Records {
			t.Errorf("%s: %+v of %d records", d.Dataset, d.Fates, d.Records)
		}
	}
	for _, w := range res.Report.Warnings {
		if w.Code == ingest.WarnReconcileMismatch {
			t.Fatalf("the four add up, and the report warns: %+v", res.Report.Warnings)
		}
	}
	// the census follows the records: k3 is fixed, k4 loses its rule's label, a row is added
	texts["ds_r"] = "rack,tag,label\nk1,T1,L1\nk2,T2,L2\nk3,T3,L3\nk4,T4,\nk5,T5,L5\n"
	res = pgingestrig.FlwWhole(v, t, texts, pgingestrig.RdfT0.Add(13*time.Hour))
	if r := recFates(t, res, "ds_r"); *r != (ingest.ReportFates{Used: 4, Filtered: 1}) {
		t.Fatalf("%+v", r)
	}
}

// [REQ-480]
// A run that reads only what changed counts the rows it saw, and what it did not see is no mismatch.
func TestRecARunThatSawFewRowsCountsOnlyThem(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, recSource, recMapping))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	texts := pgingestrig.PgiTexts{"ds_r": "rack,tag,label\nk1,T1,L1\nk2,T2,L2\nk3,T3,L3\n", "ds_x": "id,val\nx1,a\n"}
	pgingestrig.FlwWhole(v, t, texts, pgingestrig.RdfT0)
	res := pgingestrig.FlwWhole(v, t, pgingestrig.PgiTexts{"ds_r": "rack,tag,label\nk1,T1,L1\nk2,T2,L2\nk3,T3,L3\n", "ds_x": "id,val\nx1,a\nx2,b\n"}, pgingestrig.RdfT0.Add(13*time.Hour))
	if r := recFates(t, res, "ds_x"); r.Total() != 2 || r.Unused != 2 {
		t.Fatalf("%+v", r)
	}
}

// [REQ-480]
// The problems of other sources are told apart from the run's own.
func TestRecTheReportCountsTheProblemsOfOtherSourcesApart(t *testing.T) {
	r := ingest.RunReportOf(ingest.RunTotals{
		Problems:      map[string]int{"invalid_value": 2},
		OtherProblems: map[string]int{"source_conflict": 3},
		Receive:       []ingest.ReceivedDataset{{Dataset: "ds_a", Records: 4, Fates: &ingest.SettleFates{Used: 2, Filtered: 1, Problem: 0, Unused: 0}}},
	}, nil)
	if len(r.Problems) != 1 || r.Problems[0].Code != "invalid_value" || r.Problems[0].Count != 2 {
		t.Fatalf("%+v", r.Problems)
	}
	if len(r.OtherSources) != 1 || r.OtherSources[0].Code != "source_conflict" || r.OtherSources[0].Count != 3 {
		t.Fatalf("%+v", r.OtherSources)
	}
	if len(r.Warnings) != 1 || r.Warnings[0].Code != ingest.WarnReconcileMismatch || r.Warnings[0].Count != 1 {
		t.Fatalf("3 of 4 records are counted, which is a mismatch: %+v", r.Warnings)
	}
}
