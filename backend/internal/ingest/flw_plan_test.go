package ingest

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The bundle of the plans of a run and the report of a run (ADR-0129).

// [REQ-989]
func TestFlwTheBundleOfThePlansIsOfOneModelAndOneSourceEachAndItsDefinitionSetIsTheDefinitions(t *testing.T) {
	plan := flwPlanOf(t, flwMapping)
	b := flwBundle(t)
	if b.DefinitionSet() != flwBundle(t).DefinitionSet() {
		t.Error("the same definitions are two sets")
	}
	changed, err := NewPlanBundle(map[int64]*Plan{flwSrc: flwPlanOf(t, strings.Replace(flwMapping, `"basis":"observed"`, `"basis":"declared"`, 1))})
	if err != nil || changed.DefinitionSet() == b.DefinitionSet() {
		t.Errorf("a mapping that changed is the same set: %v", err)
	}
	moved, err := NewPlanBundle(map[int64]*Plan{flwSrc + 1: plan})
	if err != nil || moved.DefinitionSet() == b.DefinitionSet() {
		t.Errorf("a source put to the KG again is the same set: %v", err)
	}
	old, err := sxCompile(t, flwSource, flwMapping, false)
	if err != nil {
		t.Fatal(err)
	}
	for name, plans := range map[string]map[int64]*Plan{
		"none": {}, "a plan that is not there": {1: nil}, "a plan of the current flow": {1: old}, "one source twice": {1: plan, 2: plan},
	} {
		if _, err := NewPlanBundle(plans); kernel.CodeOf(err) != kernel.CodeInvalidValue {
			t.Errorf("%s: %v", name, err)
		}
	}
	byID, err := NewPlanBundleByID(map[string]*Plan{"src_flw": plan}, map[string]int64{"src_flw": flwSrc})
	if err != nil || byID.DefinitionSet() != b.DefinitionSet() {
		t.Errorf("the bundle by the ids of the sources: %v", err)
	}
	for name, c := range map[string]struct {
		plans map[string]*Plan
		nos   map[string]int64
	}{
		"a number too many": {map[string]*Plan{"src_flw": plan}, map[string]int64{"src_flw": 1, "src_x": 2}},
		"no number":         {map[string]*Plan{"src_flw": plan}, map[string]int64{"src_x": 1}},
		"another source":    {map[string]*Plan{"src_x": plan}, map[string]int64{"src_x": 1}},
	} {
		if _, err := NewPlanBundleByID(c.plans, c.nos); kernel.CodeOf(err) != kernel.CodeInvalidValue {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the comparison retires what the deletion rule of each dataset says
	at := time.Date(2031, 1, 1, 0, 0, 0, 5e8, time.UTC)
	st := b.rawDiffStart(flwSrc, at, FlowSizes{RawDiffRows: 3})
	if !st.Now.Equal(at) || st.BucketRows != 3 || len(st.Datasets) != 2 || !st.Datasets[0].Retire || st.Datasets[1].Retire {
		t.Errorf("the start of the comparison: %+v", st)
	}
	if RunTimeText(at) != "2031-01-01T00:00:00Z" || b.recomputeStart(at, FlowSizes{}).Seen != RunTimeText(at) {
		t.Error("the time the values were seen is the time of the run to the second")
	}
	if p, ok := b.Plan(flwSrc); !ok || p.Source.ID != "src_flw" {
		t.Error("the plan of the source")
	}
}

// flwKeys is the paths of the fields of a JSON value, a list's fields under its name and [].
func flwKeys(prefix string, v any, out map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			out[prefix+k] = true
			flwKeys(prefix+k+".", child, out)
		}
	case []any:
		for _, child := range x {
			flwKeys(strings.TrimSuffix(prefix, ".")+"[].", child, out)
		}
	}
}

// flwReportFields is the fields of the report, as a REST answer gives them: none is renamed or taken away (other_sources was added by ADR-0196: the problems of the records of the sources the run did not read).
const flwReportFields = `at coverage coverage.complete coverage.incomplete coverage.seen_only datasets datasets[].added datasets[].coverage datasets[].dataset ` +
	`datasets[].deleted datasets[].duplicates datasets[].modified datasets[].pages datasets[].records datasets[].released datasets[].returned ` +
	`datasets[].skipped datasets[].unchanged datasets[].unreadable datasets[].unseen diff diff.chunks diff.fingerprint diff.retired_objects diff.rows ` +
	`diff.tally diff.tally[].change diff.tally[].kind diff.tally[].rows diff.tally[].type expand expand.everything expand.expand_retiring_new ` +
	`expand.old_objects identify identify.bound identify.dropped identify.left identify.lost_claims identify.new_keys identify.new_objects ` +
	`identify.unresolved identify.unsettled isolate isolate.cardinality isolate.idents isolate.missing isolate.retiring links links.ambiguous ` +
	`links.conflicts links.links links.lost links.missing other_sources problems problems[].code problems[].count recompute recompute.decided_by_source_id ` +
	`recompute.empty recompute.isolated recompute.left recompute.multi_source_attributes recompute.objects recompute.recompute_retiring_all ` +
	`recompute.too_many recompute.unreadable warnings warnings[].code warnings[].count`

// [REQ-991]
func TestFlwTheReportOfARunHasTheFieldsOfTheDesignAndCountsTheStepsOfTheRun(t *testing.T) {
	reg := sxRegistry(t)
	rack, _ := reg.ObjectTypeByName("Rack")
	mounted, _ := reg.LinkTypeByName("MOUNTED_IN")
	fp := kernel.HashBytes([]byte("chunks"))
	totals := RunTotals{
		At: time.Date(2031, 1, 1, 9, 0, 0, 0, time.FixedZone("x", 3600)),
		Receive: []ReceivedDataset{{Dataset: "ds_racks", Pages: 2, Records: 5, Coverage: CoverageComplete, Problems: map[string]int{"missing_identity": 2}},
			{Dataset: "ds_servers", Coverage: CoverageSeenOnly}, {Dataset: "ds_vms", Coverage: CoverageIncomplete, Skipped: 1}},
		RawDiff:   RawDiffReport{Counts: []RawDiffCounts{{Dataset: "ds_racks", Added: 4, Duplicates: 1}}},
		Identify:  IdentifyCounts{NewObjects: 4, Unsettled: 2, Left: 1},
		Expand:    ExpandCounts{Retiring: 1, OldObjects: 3},
		Recompute: RecomputeCounts{Objects: 4, Retiring: 2, Left: 1, TooMany: 1, MultiSource: 5, BySourceID: 2},
		Diff: DiffCounts{Rows: 3, Chunks: 2, Fingerprint: fp, Tally: []DiffTally{{Kind: DiffLink, TypeNo: mounted.LinkTypeNo, Change: DiffAdded, Rows: 1},
			{Kind: DiffObject, TypeNo: rack.TypeNo, Change: DiffRetired, Rows: 1}, {Kind: DiffObject, TypeNo: 9999, Change: DiffAdded, Rows: 1}}},
		Problems: map[string]int{"missing_identity": 1, "invalid_value": 3, "none": 0},
	}
	r := RunReportOf(totals, reg)
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	flwKeys("", v, keys)
	var got []string
	for k := range keys {
		got = append(got, k)
	}
	sort.Strings(got)
	if strings.Join(got, " ") != flwReportFields {
		t.Errorf("the fields of the report are\n%s\nand the design says\n%s", strings.Join(got, " "), flwReportFields)
	}
	want := `{"code":"invalid_value","count":3},{"code":"missing_identity","count":3}`
	if !strings.Contains(string(b), `"problems":[`+want+`]`) || !strings.Contains(string(b), `"warnings":[{"code":"identify_left","count":1},{"code":"identify_unsettled","count":2},{"code":"recompute_left","count":1}]`) {
		t.Errorf("the problems and the warnings: %s", b)
	}
	if r.At != "2031-01-01T08:00:00Z" || r.Coverage != (ReportCoverage{Complete: 1, SeenOnly: 1, Incomplete: 1}) || r.Datasets[0].Added != 4 || r.Datasets[2].Skipped != 1 ||
		r.Diff.Fingerprint != fp.String()[:12] || r.Diff.RetiredObjects != 1 || r.Expand.RetiringNew != 1 || r.Recompute.RetiringAll != 2 ||
		r.Recompute.MultiSource != 5 || r.Recompute.BySourceID != 2 {
		t.Errorf("the report: %s", b)
	}
	if tally := r.Diff.Tally; tally[0].Type != "Rack" || tally[1].Type != "#9999" || tally[2].Type != "MOUNTED_IN" || tally[2].Kind != DiffLink {
		t.Errorf("the rows of the difference by type: %+v", tally)
	}
	if empty := RunReportOf(RunTotals{}, nil); empty.At != "" || empty.Datasets == nil || empty.Problems == nil || empty.Diff.Tally == nil || empty.Diff.Fingerprint != "000000000000" {
		t.Errorf("the report of a run that counted nothing: %+v", empty)
	}
	if reportTypeName(nil, DiffLink, 1) != "#1" || reportTypeName(reg, DiffLink, 99999) != "#99999" {
		t.Error("a type the model does not have is named by its number")
	}
}
