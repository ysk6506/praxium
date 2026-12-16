package ingest

import (
	"context"
	"slices"
	"testing"
)

// Defects of a real run that fail or stop it, on small synthetic data (ADR-0237). Every helper here starts with rbk.

// [REQ-1400]
func TestRbkARecordKeptUnderAnotherNumberOfColumnsMakesNoKeyAndLeavesAProblemInsteadOfFailingTheRun(t *testing.T) {
	r := loaded(t)
	keys := NewPlanKeys(map[int64]*Plan{1: r.plan})
	rows := []RebuildRow{
		{Rid: 10, SrcNo: 1, Dataset: "ds_racks", Key: "RK1", Fields: []string{"RK1", "rack-a", "42"}},
		{Rid: 11, SrcNo: 1, Dataset: "ds_racks", Key: "RK2", Fields: []string{"RK2", "rack-b"}},
	}
	out, err := rebuildByDataset(keys, rows)
	if err != nil {
		t.Fatalf("a record whose cells are not the columns failed the identification: %v", err)
	}
	by := map[int64]RebuiltRow{}
	for _, o := range out {
		by[o.Rid] = o
	}
	if len(out) != 2 || len(by[10].Keys) == 0 || len(by[11].Keys) != 0 || len(by[11].Problems) == 0 || by[11].Problems[0].Kind != ProblemShapeChanged {
		t.Errorf("the rows came out as %+v", out)
	}
	if _, misfit := keys.Misfit(1, "ds_racks", 3); misfit {
		t.Error("a record with the cells of the columns is a misfit")
	}
	if _, misfit := keys.Misfit(9, "ds_racks", 1); misfit {
		t.Error("a source with no plan is a misfit")
	}
	feed := slices.IndexFunc(r.plan.IdentifyFeeds(1), func(f IdentifyFeed) bool { return f.Creates })
	asks := AskRow{Round: 1, Label: 9, SrcNo: 1, Dataset: "ds_racks", Key: "RK2", Fields: []string{"RK2"}, Feed: feed}
	if _, err := keys.Answer(asks); err == nil {
		t.Error("the key maker took cells that are not the columns")
	}
	if _, misfit := keys.Misfit(1, "ds_racks", len(asks.Fields)); !misfit {
		t.Error("the cells of an ask that are not the columns are not a misfit")
	}
}

// [REQ-1401]
func TestRbkTheSafeguardsDoNotCountADatasetReadOnlyForTheValuesOfItsChildrenAsLeftOut(t *testing.T) {
	policy, err := CommandLinePolicy(nil)
	if err != nil {
		t.Fatal(err)
	}
	collect := false
	k := flwKitOf(t)
	plan := k.flow.Plans.plans[flwSrc]
	plan.Source.Datasets = append(slices.Clone(plan.Source.Datasets), Dataset{ID: "ds_ids", Collect: &collect})
	k.flow.Guard = &Safeguard{Policy: policy, Live: grdLiveOf(nil)}
	res, err := flwGo(k, context.Background(), nil)
	if err != nil || res.End.Stage != RunCanceled || res.End.Verdict != `[{"code":"incomplete","datasets":2,"left_out":2,"stop":true}]` {
		t.Errorf("a run with a helper dataset came out as %+v (%v): the helper is not a dataset left out", res.End, err)
	}
}
