package observe_test

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// A caller whose grants cut the rows of PhysicalServer by object conditions (ADR-0204) reads the health and the metrics of what it reads, but no number made
// over the rows it may not read (ADR-0203 decision 8). Rack is read whole by this caller; the names are made up.

// cutScope reads Rack whole and PhysicalServer by a condition on its rows.
func cutScope(t *testing.T) observe.Scope {
	t.Helper()
	return scopeOf(t, "Rack", "PhysicalServer").WithRows(func(name string) bool { return name == "Rack" })
}

func rowCutWorld(t *testing.T) (*observe.Service, *observe.Mem) {
	t.Helper()
	ctx := context.Background()
	min := 0.9
	fill, problems := observe.ObjectiveDoc{ID: "servers-named", Target: observe.Target{Kind: observe.ResObjectType, ID: "PhysicalServer"}, Kind: observe.ObjFillRate,
		Threshold: observe.Threshold{Min: &min}}.Normalize()
	fresh, problems2 := observe.ObjectiveDoc{ID: "servers-fresh", Target: observe.Target{Kind: observe.ResFeed, ID: "f_servers"}, Kind: observe.ObjFreshness,
		Threshold: observe.Threshold{Within: "6h"}}.Normalize()
	if len(problems)+len(problems2) > 0 {
		t.Fatal(problems, problems2)
	}
	d := runDefs()
	d.objs = []observe.Objective{fill, fresh}
	svc, st := newService(t, d, kernel.NewManualClock(epoch))
	// a run that received no record of ds_servers: the dataset has no data, and what is made of it is affected
	if err := svc.Record(ctx, succeeded(1, "src_inventory", epoch.Add(-time.Minute), report(0, 0))); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Evaluate(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	at := epoch.Add(-time.Minute)
	var sigs []observe.Signal
	for _, typ := range []string{"Rack", "PhysicalServer"} {
		sigs = append(sigs, observe.Signal{KG: "kg-test-1", Kind: observe.ResObjectType, ID: typ, Metric: observe.MObjectsTotal, Window: observe.WindowVersion, At: at, Value: 7, Num: 7, Seq: 5})
	}
	if err := st.AppendSignals(ctx, sigs); err != nil {
		t.Fatal(err)
	}
	return svc, st
}

func hasCheck(h observe.Health, name string) bool {
	for _, c := range h.Checks {
		if c.Name == name {
			return true
		}
	}
	return false
}

// [REQ-181] the health of what is made of the cut rows keeps its state and drops the reasons that are numbers over the rows or the records: the caller is not
// told that a dataset received no record.
func TestACutCallerIsNotToldWhatTheRowsAre(t *testing.T) {
	ctx := context.Background()
	svc, _ := rowCutWorld(t)
	whole, err := svc.Health(ctx, "main", observe.WholeScope())
	if err != nil {
		t.Fatal(err)
	}
	ds := healthOf(t, whole.Rows, observe.ResDataset, "src_inventory/ds_servers")
	if ds.State != observe.Degraded || !hasCheck(ds, observe.CheckNoData) {
		t.Fatalf("a caller that reads everything: %+v", ds)
	}
	cut, err := svc.Health(ctx, "main", cutScope(t))
	if err != nil {
		t.Fatal(err)
	}
	got := healthOf(t, cut.Rows, observe.ResDataset, "src_inventory/ds_servers")
	if got.State != observe.Degraded || hasCheck(got, observe.CheckNoData) {
		t.Errorf("the dataset of the cut rows: its state stays, its count goes: %+v", got)
	}
	srv := healthOf(t, cut.Rows, observe.ResObjectType, "PhysicalServer")
	if srv.State != observe.AffectedUpstream || len(srv.Causes) != 1 || srv.Causes[0].Check != "" || srv.Causes[0].ID != "src_inventory/ds_servers" {
		t.Errorf("the cause of a type that is cut names the dataset and not what is wrong with its records: %+v", srv.Causes)
	}
	// what is read whole keeps its reasons
	rack := healthOf(t, cut.Rows, observe.ResObjectType, "Rack")
	if rack.State != observe.Healthy {
		t.Errorf("Rack: %+v", rack)
	}
	if cut.Hidden != nil {
		t.Errorf("the number of what is hidden is told to a caller that reads by condition: %d", *cut.Hidden)
	}
}

// [REQ-150] [REQ-181] the quality of a type whose rows are cut is not given to the caller: a list leaves it out and says that something is hidden, and a caller
// that names it is refused with a code of its own. The type that is read whole is given.
func TestTheQualityOfCutRowsIsLeftOutOrRefused(t *testing.T) {
	ctx := context.Background()
	svc, _ := rowCutWorld(t)
	ans, err := svc.Quality(ctx, "main", observe.QualityQuery{Metrics: []string{observe.MObjectsTotal}}, cutScope(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(ans.Series) != 1 || ans.Series[0].ID != "Rack" || !ans.AnyHid {
		t.Errorf("the series of the cut caller: %+v hidden %v", ans.Series, ans.AnyHid)
	}
	if _, err := svc.Quality(ctx, "main", observe.QualityQuery{Metrics: []string{observe.MObjectsTotal}, Kind: observe.ResObjectType, ID: "PhysicalServer"}, cutScope(t)); kernel.CodeOf(err) != observe.CodeRowScope {
		t.Errorf("a type that is cut, named: %v", err)
	}
	if got, err := svc.Quality(ctx, "main", observe.QualityQuery{Metrics: []string{observe.MObjectsTotal}, Kind: observe.ResObjectType, ID: "Rack"}, cutScope(t)); err != nil || len(got.Series) != 1 {
		t.Errorf("a type that is read whole: %v %+v", err, got.Series)
	}
}

// [REQ-180] the signals of a dataset that is made into cut rows are not given with the numbers of the records; the metrics of how a run went are.
func TestTheSignalsOfCutRowsAreLeftOutOrRefused(t *testing.T) {
	ctx := context.Background()
	svc, _ := rowCutWorld(t)
	all, _, err := svc.Signals(ctx, observe.SeriesQuery{KG: "main", Limit: 500}, observe.WholeScope())
	if err != nil {
		t.Fatal(err)
	}
	cutPts, _, err := svc.Signals(ctx, observe.SeriesQuery{KG: "main", Limit: 500}, cutScope(t))
	if err != nil {
		t.Fatal(err)
	}
	var sawDuration bool
	for _, sg := range cutPts {
		if sg.ID == "src_inventory/ds_servers" && observe.AggregateMetric(sg.Metric) {
			t.Errorf("a number over the cut rows is given: %+v", sg)
		}
		if sg.Metric == observe.MObjectsCreated && sg.ID == "PhysicalServer" || sg.Metric == observe.MObjectsTotal && sg.ID == "PhysicalServer" {
			t.Errorf("a count of the cut type is given: %+v", sg)
		}
		if sg.Metric == observe.MRunDuration {
			sawDuration = true
		}
	}
	if !sawDuration || len(cutPts) >= len(all) {
		t.Errorf("how a run went is given and the counts are not: %d of %d, duration %v", len(cutPts), len(all), sawDuration)
	}
	_, _, err = svc.Signals(ctx, observe.SeriesQuery{KG: "main", Kind: observe.ResDataset, ID: "src_inventory/ds_servers", Metrics: []string{observe.MRecordsReceived}}, cutScope(t))
	if kernel.CodeOf(err) != observe.CodeRowScope {
		t.Errorf("the records of a dataset of cut rows, named: %v", err)
	}
	if _, _, err := svc.Signals(ctx, observe.SeriesQuery{KG: "main", Kind: observe.ResDataset, ID: "src_inventory/ds_racks", Metrics: []string{observe.MRecordsReceived}}, cutScope(t)); err != nil {
		t.Errorf("the records of a dataset that is made into rows read whole: %v", err)
	}
}

// [REQ-182] an objective over the rows or the records of what is cut is left out for the caller; one over the age of the runs is not.
func TestObjectivesOverCutRowsAreLeftOut(t *testing.T) {
	ctx := context.Background()
	svc, _ := rowCutWorld(t)
	all, err := svc.Objectives(ctx, "main", observe.WholeScope())
	if err != nil || len(all) != 2 {
		t.Fatalf("%v %d", err, len(all))
	}
	cut, err := svc.Objectives(ctx, "main", cutScope(t))
	if err != nil || len(cut) != 1 || cut[0].Objective.ID != "servers-fresh" {
		t.Errorf("the objectives of the cut caller: %v %+v", err, cut)
	}
}

// [REQ-187] the hint on an answer says what is late, and for a type whose rows are cut not what is wrong with its records.
func TestTheHintOfACutCallerNamesNoCountReason(t *testing.T) {
	ctx := context.Background()
	svc, _ := rowCutWorld(t)
	h, err := svc.Hint(ctx, "main", []observe.Read{{Type: "PhysicalServer"}}, false, cutScope(t))
	if err != nil || !h.HasUnhealthyInputs || len(h.Items) != 1 || h.Items[0].Cause == nil || h.Items[0].Cause.Check != "" {
		t.Fatalf("%v %+v", err, h)
	}
	w, err := svc.Hint(ctx, "main", []observe.Read{{Type: "PhysicalServer"}}, false, observe.WholeScope())
	if err != nil || len(w.Items) != 1 || w.Items[0].Cause == nil || w.Items[0].Cause.Check != observe.CheckNoData {
		t.Fatalf("%v %+v", err, w)
	}
}

// [REQ-181] a scope cut by rows that is given no judgement of the rows reads no number at all.
func TestACutScopeWithoutAJudgementOfRowsReadsNoNumber(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	sc := observe.NewScope(reg, false, false, func(string) (bool, model.Sensitivity) { return true, model.SensitivityOpen }).WithRows(nil)
	if sc.Counts(observe.ResObjectType, "Rack", nil) {
		t.Error("a type is read whole with no judgement of the rows")
	}
}
