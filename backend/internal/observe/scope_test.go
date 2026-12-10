package observe_test

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

func scopeOf(t *testing.T, types ...string) observe.Scope {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	return observe.NewScope(reg, false, false, func(name string) (bool, model.Sensitivity) {
		for _, x := range types {
			if x == name {
				return true, model.SensitivityOpen
			}
		}
		return false, ""
	})
}

func failingInventory(t *testing.T) (*observe.Service, observe.EvalResult) {
	t.Helper()
	ctx := context.Background()
	svc, _ := newService(t, runDefs(), kernel.NewManualClock(epoch))
	if err := svc.Record(ctx, succeeded(1, "src_metrics", epoch.Add(-time.Minute), observe_report("ds_state", 3))); err != nil {
		t.Fatal(err)
	}
	if err := svc.Record(ctx, succeeded(3, "src_inventory", epoch.Add(-90*time.Minute), report(10, 0))); err != nil {
		t.Fatal(err)
	}
	if err := svc.Record(ctx, failed(2, "src_inventory", epoch)); err != nil {
		t.Fatal(err)
	}
	res, err := svc.Evaluate(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	return svc, res
}

// [REQ-181] the health a caller reads is cut by what its grants let it read of the KG (the one place that judges it): a type it does not read is not in it,
// a source is in it only when a type made of it is read, the causes it is told are the ones it may see, and the counts do not include what is hidden.
func TestHealthIsCutByWhatTheCallerReads(t *testing.T) {
	ctx := context.Background()
	svc, _ := failingInventory(t)
	all, err := svc.Health(ctx, "main", observe.WholeScope())
	if err != nil || all.Hidden == nil || *all.Hidden != 0 {
		t.Fatalf("%v %+v", err, all.Hidden)
	}
	// the caller reads Rack only: Rack, its attributes, the source and the datasets and feed that make it; not PhysicalServer, not the other source
	rack, err := svc.Health(ctx, "main", scopeOf(t, "Rack"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range rack.Rows {
		seen[r.Kind+" "+r.ID] = true
	}
	for _, want := range []string{"object_type Rack", "attribute Rack.name", "source src_inventory", "feed f_racks"} {
		if !seen[want] {
			t.Errorf("%s is hidden from a caller that reads Rack", want)
		}
	}
	for _, not := range []string{"object_type PhysicalServer", "source src_metrics", "feed f_state", "link_type installed_in"} {
		if seen[not] {
			t.Errorf("%s is shown to a caller that does not read it", not)
		}
	}
	if !rack.AnyHid || rack.Hidden != nil || len(rack.Rows)+1 > len(all.Rows) {
		t.Errorf("hidden: any %v, count %v, rows %d of %d", rack.AnyHid, rack.Hidden, len(rack.Rows), len(all.Rows))
	}
	if ry := rack.ByState[observe.AffectedUpstream]; ry == 0 {
		t.Errorf("the counts: %+v", rack.ByState)
	}
	// a caller that reads nothing sees nothing
	none, err := svc.Health(ctx, "main", scopeOf(t))
	if err != nil || len(none.Rows) != 0 {
		t.Errorf("%v %d", err, len(none.Rows))
	}
	// the detail of a resource that is hidden is not found, and a visible one lists what is made of it as far as the caller sees
	if _, err := svc.Detail(ctx, "main", observe.ResObjectType, "PhysicalServer", scopeOf(t, "Rack")); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Errorf("a hidden resource: %v", err)
	}
	d, err := svc.Detail(ctx, "main", observe.ResSource, "src_inventory", observe.WholeScope())
	if err != nil || d.ByKind[observe.ResDataset] != 2 || d.ByKind[observe.ResObjectType] != 2 || d.Row.State != observe.Failing {
		t.Errorf("what is made of the failing source: %v %+v", err, d.ByKind)
	}
}

// [REQ-187] an answer carries a hint: whether the types and attributes it was read from are made of data that is late or broken, the worst state and, up to
// a bound, which of them and the root cause; an input that no run has judged is not counted.
func TestTheHintOnAnAnswer(t *testing.T) {
	ctx := context.Background()
	svc, _ := failingInventory(t)
	h, err := svc.Hint(ctx, "main", []observe.Read{{Type: "Rack", Attributes: []string{"name"}}, {Type: "Switch"}}, false, observe.WholeScope())
	if err != nil {
		t.Fatal(err)
	}
	if !h.HasUnhealthyInputs || h.WorstState != observe.AffectedUpstream || h.Total != 2 || len(h.Items) != 2 {
		t.Fatalf("the hint: %+v", h)
	}
	if c := h.Items[0].Cause; c == nil || c.ID != "src_inventory" || c.Check != observe.CheckRunFailed {
		t.Errorf("the cause: %+v", h.Items[0])
	}
	if b, _ := svc.Hint(ctx, "main", []observe.Read{{Type: "Rack", Attributes: []string{"name", "name"}}}, true, observe.WholeScope()); b.Total != 2 || len(b.Items) > observe.BriefHintItems {
		t.Errorf("a brief hint: %+v", b)
	}
	// what is healthy is no item
	ok, _ := svc.Hint(ctx, "main", []observe.Read{{Type: "PhysicalServer", Attributes: []string{"oper_state"}}}, false, observe.WholeScope())
	if ok.HasUnhealthyInputs && ok.Items[0].ID != "PhysicalServer" {
		t.Errorf("a type made of a healthy source: %+v", ok)
	}
	none, _ := svc.Hint(ctx, "main", []observe.Read{{Type: "Unheard"}}, false, observe.WholeScope())
	if none.HasUnhealthyInputs || none.WorstState != observe.Unknown || none.Total != 0 {
		t.Errorf("nothing known: %+v", none)
	}
}

// [REQ-181] the signals the caller reads are cut by the same scope.
func TestSignalsAreCutByScope(t *testing.T) {
	ctx := context.Background()
	svc, _ := failingInventory(t)
	all, trunc, err := svc.Signals(ctx, observe.SeriesQuery{KG: "main", Metrics: []string{observe.MObjectsCreated}}, observe.WholeScope())
	if err != nil || trunc {
		t.Fatal(err)
	}
	_ = all
	cut, _, err := svc.Signals(ctx, observe.SeriesQuery{KG: "main", Metrics: []string{observe.MRecordsReceived}}, scopeOf(t, "Rack"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range cut {
		if s.ID == "src_metrics/ds_state" {
			t.Errorf("a dataset that makes no type the caller reads: %+v", s)
		}
	}
	if len(cut) == 0 {
		t.Error("the caller sees no dataset of a type it reads")
	}
}

// [REQ-181]
// A caller whose grants cover some types and not others (no cut rows) is told the numbers of the records of a source, a dataset or a feed only when it reads
// every type that is made of it: the records of a source that makes a type it reads and another it does not would give it the size of the other (R3-18,
// ADR-0220). What it reads whole is given as before.
func TestATypeOnlyCallerIsNotToldTheRecordsOfASourceThatMakesATypeItCannotRead(t *testing.T) {
	ctx := context.Background()
	svc, _ := rowCutWorld(t)
	records := func(kind, id string, sc observe.Scope) error {
		_, _, err := svc.Signals(ctx, observe.SeriesQuery{KG: "main", Kind: kind, ID: id, Metrics: []string{observe.MRecordsReceived}}, sc)
		return err
	}
	rackOnly, both := scopeOf(t, "Rack"), scopeOf(t, "Rack", "PhysicalServer")
	if err := records(observe.ResSource, "src_inventory", rackOnly); kernel.CodeOf(err) != observe.CodeRowScope {
		t.Errorf("the records of a source that makes a type the caller cannot read: %v", err)
	}
	if err := records(observe.ResSource, "src_inventory", both); err != nil {
		t.Errorf("the records of a source whose types the caller reads: %v", err)
	}
	if err := records(observe.ResDataset, "src_inventory/ds_racks", rackOnly); err != nil {
		t.Errorf("the records of a dataset that makes only a type the caller reads: %v", err)
	}
}
