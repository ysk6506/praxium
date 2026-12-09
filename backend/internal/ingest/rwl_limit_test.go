package ingest

import (
	"context"
	"strings"
	"testing"
)

// [REQ-656] The receiving counts the rows of a dataset itself: a reader that does not keep to the limit it was asked for still ends the
// dataset as not complete, and nothing of the page that passed the limit is used.
func TestRowLimitOfTheNewFlowEndsADatasetThatPassedItNotComplete(t *testing.T) {
	row := func(k string) Row {
		return Row{Key: k, Line: 2, Fields: map[string]string{"asset_id": k, "rack_name": "r"}}
	}
	script := sxScript{pages: []Page{
		{Dataset: "ds_racks", No: 0, Rows: []Row{row("RK1"), row("RK2")}},
		{Dataset: "ds_racks", No: 1, Rows: []Row{row("RK3"), row("RK4")}},
		{Dataset: "ds_racks", No: 2, Last: true, End: Completeness{Complete: true}},
	}}
	plan := sxScalePlan(t, sourceJSON, mappingJSON)
	plan.Source.Limits = &Limits{MaxDatasetRows: 3}
	mem := &sxMemory{}
	rep, err := Intake{Reader: script, Sink: mem, Plan: plan}.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	d := rep.Datasets[0]
	if d.Complete || !strings.Contains(d.Reason, "3 data rows") || !strings.Contains(d.Reason, "max_dataset_rows") {
		t.Fatalf("a dataset over the limit is not complete and the reason names the limit: %+v", d)
	}
	if n := len(mem.records("ds_racks")); n != 2 {
		t.Fatalf("the page that passed the limit is not staged, so %d rows: ", n)
	}
}

func TestRowLimitDefaultsToFiftyMillionAndTheServerValueIsKept(t *testing.T) {
	if datasetRowLimit(nil, 0) != 50_000_000 || datasetRowLimit(nil, 7) != 7 || datasetRowLimit(&Limits{MaxDatasetRows: 9}, 7) != 9 {
		t.Fatal("the limit is the source's, else the server's, else fifty million")
	}
	if (Limits{}).WithDefaults().MaxDatasetRows != 50_000_000 {
		t.Fatal("the default of the limits")
	}
	var l *Limits = &Limits{MaxDatasetRows: HardMaxDatasetRows + 1}
	c := &collector{}
	l.check(c, "src")
	if len(c.list) == 0 {
		t.Fatal("a limit above the hard limit is a definition error")
	}
}
