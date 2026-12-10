package observe_test

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// What waits for a source that is not collected yet (REQ-478, ADR-0205) is no problem: the run report keeps it apart from the problems, and the signals of the
// run do not count it as one, so the health of the source and of what is made of it is not made worse by it.

// waitingReport is a report of a run that read both datasets whole, where three rows of ds_servers wait for a source that is not collected: they are set
// aside and are no problems, and the four ends of the records still add up to the records received.
func waitingReport() ingest.RunReport {
	r := report(10, 0)
	r.Datasets[0].Fates = &ingest.ReportFates{Used: 7, Unused: 3}
	r.Waiting = []ingest.ReportCount{{Code: "link_target_missing", Count: 3}}
	r.WaitingSources = []string{"src_metrics"}
	return r
}

// [REQ-180] the waiting rows of a run are not counted as problem records, and the reconciliation of the dataset stays balanced.
func TestWaitingRowsAreNoProblemsInTheSignalsOfARun(t *testing.T) {
	var problems, balanced, reconciled int
	for _, sg := range observe.FromRun(succeeded(7, "src_inventory", epoch, waitingReport())) {
		switch {
		case sg.Metric == observe.MProblemRecords:
			problems++
		case sg.Metric == observe.MReconciliation && sg.ID == "src_inventory/ds_servers":
			reconciled++
			if sg.Value == 1 {
				balanced++
			}
		case sg.Metric == observe.MRecordOutcome && sg.ID == "src_inventory/ds_servers" && sg.Detail == "problem" && sg.Num != 0:
			t.Errorf("a waiting row is told as a problem: %+v", sg)
		}
	}
	if problems != 0 || reconciled != 1 || balanced != 1 {
		t.Errorf("problem signals %d, reconciliation signals %d, balanced %d", problems, reconciled, balanced)
	}
}

// [REQ-181] a source whose rows wait for another source is healthy, and so is what is made of it.
func TestASourceWhoseRowsWaitIsHealthy(t *testing.T) {
	ctx := context.Background()
	svc, _ := newService(t, runDefs(), kernel.NewManualClock(epoch))
	if err := svc.Record(ctx, succeeded(1, "src_inventory", epoch, waitingReport())); err != nil {
		t.Fatal(err)
	}
	res, err := svc.Evaluate(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []struct{ kind, id string }{{observe.ResSource, "src_inventory"}, {observe.ResDataset, "src_inventory/ds_servers"}, {observe.ResFeed, "f_servers"}, {observe.ResObjectType, "PhysicalServer"}} {
		if h := healthOf(t, res.Rows, id.kind, id.id); h.State != observe.Healthy {
			t.Errorf("%s %s: %+v", id.kind, id.id, h)
		}
	}
}

// waitingFor is a report of a run whose three rows wait for the source src_metrics, which is not collected for the reason given.
func waitingFor(reason string) ingest.RunReport {
	r := waitingReport()
	r.WaitingFor = []ingest.WaitingFor{{Source: "src_metrics", Reason: reason, Count: 3}}
	return r
}

// [REQ-180] [REQ-478] the rows of a run that wait for a source are a signal of the pipeline of their source, by the reason that source is not collected and its id.
func TestTheRowsThatWaitAreASignalByTheSourceTheyWaitFor(t *testing.T) {
	var got []observe.Signal
	for _, sg := range observe.FromRun(succeeded(7, "src_inventory", epoch, waitingFor(ingest.WaitSourceDisabled))) {
		if sg.Metric == observe.MWaitingRecords {
			got = append(got, sg)
		}
	}
	if len(got) != 1 || got[0].Kind != observe.ResPipeline || got[0].ID != "src_inventory" || got[0].Detail != "source_disabled:src_metrics" || got[0].Num != 3 {
		t.Fatalf("the signals of the wait: %+v", got)
	}
	if err := got[0].Validate(); err != nil {
		t.Errorf("the signal does not pass the catalog: %v", err)
	}
}

// waitingRuns records runs of src_inventory at the hours given before the evaluation, one that waits for src_metrics (wait) or one that does not.
func waitingRuns(t *testing.T, svc *observe.Service, runs map[int]bool) {
	t.Helper()
	n := int64(0)
	for _, hoursAgo := range []int{6, 5, 4, 3, 2, 1} {
		wait, ok := runs[hoursAgo]
		if !ok {
			continue
		}
		n++
		rep := report(10, 0)
		if wait {
			rep = waitingFor(ingest.WaitNotYetIngested)
		}
		if err := svc.Record(context.Background(), succeeded(n, "src_inventory", epoch.Add(-time.Duration(hoursAgo)*time.Hour), rep)); err != nil {
			t.Fatal(err)
		}
	}
}

// [REQ-181] [REQ-478] rows that have waited for another source for longer than twice its period make the health of the source that waits degraded, with a check that
// names the source waited for, and a signal of how far the wait is over that time; a failed run between does not end the wait, and a run whose rows do not wait does.
func TestAWaitThatGoesOnTooLongIsADegradedHealthThatNamesTheSourceWaitedFor(t *testing.T) {
	ctx := context.Background()
	check := observe.CheckWaitingPrefix + "src_metrics"
	t.Run("too long", func(t *testing.T) {
		svc, st := newService(t, runDefs(), kernel.NewManualClock(epoch))
		waitingRuns(t, svc, map[int]bool{5: true, 4: true, 3: true, 2: true, 1: true})
		if err := svc.Record(ctx, failed(50, "src_inventory", epoch.Add(-90*time.Minute))); err != nil {
			t.Fatal(err)
		}
		res, err := svc.Evaluate(ctx, "main")
		if err != nil {
			t.Fatal(err)
		}
		h := healthOf(t, res.Rows, observe.ResSource, "src_inventory")
		if h.State != observe.Degraded || len(h.Checks) != 1 || h.Checks[0].Name != check || h.Checks[0].Observed != 2.5 || h.Checks[0].Threshold != 1 {
			t.Errorf("a wait of five hours for a source read every hour: %+v", h)
		}
		var ages []observe.Signal
		for _, sg := range mustSignals(t, st) {
			if sg.Metric == observe.MWaitingAge {
				ages = append(ages, sg)
			}
		}
		if len(ages) != 1 || ages[0].Detail != "not_yet_ingested:src_metrics" || ages[0].Value != 2.5 {
			t.Errorf("the signal of the age of the wait: %+v", ages)
		}
	})
	t.Run("a run that does not wait ends it", func(t *testing.T) {
		svc, _ := newService(t, runDefs(), kernel.NewManualClock(epoch))
		waitingRuns(t, svc, map[int]bool{6: true, 5: true, 4: false, 2: true, 1: true})
		res, _ := svc.Evaluate(ctx, "main")
		if h := healthOf(t, res.Rows, observe.ResSource, "src_inventory"); h.State != observe.Healthy {
			t.Errorf("a wait of two hours, since the run that did not wait: %+v", h)
		}
	})
	t.Run("not long enough", func(t *testing.T) {
		svc, _ := newService(t, runDefs(), kernel.NewManualClock(epoch))
		waitingRuns(t, svc, map[int]bool{2: true, 1: true})
		res, _ := svc.Evaluate(ctx, "main")
		if h := healthOf(t, res.Rows, observe.ResSource, "src_inventory"); h.State != observe.Healthy {
			t.Errorf("a wait of two hours: %+v", h)
		}
	})
	t.Run("no schedule", func(t *testing.T) {
		d := &defs{g: testGraph(), sources: []observe.SourceInfo{{ID: "src_inventory"}, {ID: "src_metrics"}}}
		svc, _ := newService(t, d, kernel.NewManualClock(epoch))
		waitingRuns(t, svc, map[int]bool{6: true, 1: true})
		res, _ := svc.Evaluate(ctx, "main")
		if h := healthOf(t, res.Rows, observe.ResSource, "src_inventory"); h.State != observe.Healthy {
			t.Errorf("neither source has a period, and six hours is under the default limit: %+v", h)
		}
	})
}
