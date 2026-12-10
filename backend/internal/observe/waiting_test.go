package observe_test

import (
	"context"
	"testing"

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
