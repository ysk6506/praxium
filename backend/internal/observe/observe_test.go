package observe_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

func metricsOf(sig []observe.Signal, metric string) []observe.Signal {
	var out []observe.Signal
	for _, s := range sig {
		if s.Metric == metric {
			out = append(out, s)
		}
	}
	return out
}

// [REQ-180] the signals of a run are made of its report: how it ended, what its datasets received and what became of the records, and the rows of its
// difference by type, each under a name of the closed list.
func TestSignalsOfARun(t *testing.T) {
	sig := observe.FromRun(succeeded(7, "src_inventory", epoch, report(10, 2)))
	for _, s := range sig {
		if err := s.Validate(); err != nil {
			t.Errorf("the signal %+v does not pass the catalog: %v", s, err)
		}
	}
	if r := metricsOf(sig, observe.MRunResult); len(r) != 1 || r[0].Detail != observe.ResultSucceeded || r[0].Num != 2 || r[0].Den != 2 || r[0].ID != "src_inventory" {
		t.Errorf("run_result: %+v", r)
	}
	if d := metricsOf(sig, observe.MRunDuration); len(d) != 1 || d[0].Value != 60 {
		t.Errorf("run_duration_s: %+v", d)
	}
	var problem float64
	for _, s := range metricsOf(sig, observe.MRecordOutcome) {
		if s.ID == "src_inventory/ds_servers" && s.Detail == "problem" {
			problem = s.Value
		}
	}
	if problem != 2 {
		t.Errorf("record_outcome problem = %v, want 2", problem)
	}
	if rb := metricsOf(sig, observe.MReconciliation); len(rb) != 2 || rb[0].Value != 1 {
		t.Errorf("reconciliation_balanced: %+v", rb)
	}
	created := metricsOf(sig, observe.MObjectsCreated)
	if len(created) != 1 || created[0].ID != "PhysicalServer" || created[0].Value != 10 || created[0].Kind != observe.ResObjectType {
		t.Errorf("objects_created: %+v", created)
	}
	if l := metricsOf(sig, observe.MLinksCreated); len(l) != 1 || l[0].Kind != observe.ResLinkType {
		t.Errorf("links_created: %+v", l)
	}
	if r := metricsOf(sig, observe.MObjectsRetired); len(r) != 1 || r[0].ID != "Rack" {
		t.Errorf("objects_retired: %+v", r)
	}
}

// [REQ-180] a run that failed gives its code and none of its datasets; a run that waits for a person gives the safeguard that holds it; a run that is left
// for another reason gives nothing.
func TestSignalsOfAFailedAndAHeldRun(t *testing.T) {
	sig := observe.FromRun(failed(8, "src_inventory", epoch))
	if e := metricsOf(sig, observe.MErrorCount); len(e) != 1 || e[0].Detail != "source_unreachable" {
		t.Errorf("error_count: %+v", e)
	}
	if len(metricsOf(sig, observe.MRecordsReceived)) != 0 {
		t.Errorf("a failed run gave its datasets: %+v", sig)
	}
	held := succeeded(9, "src_inventory", epoch, report(3, 0))
	held.Stage, held.Left = "", ingest.LeftAwaiting
	held.Guard = []ingest.GuardReason{{Code: ingest.GuardMassLoss, Stop: true}, {Code: ingest.GuardFirstApply}}
	sig = observe.FromRun(held)
	if h := metricsOf(sig, observe.MApplyHeld); len(h) != 1 || h[0].Detail != ingest.GuardMassLoss {
		t.Errorf("apply_held: %+v", h)
	}
	if r := metricsOf(sig, observe.MRunResult); len(r) != 1 || r[0].Detail != observe.ResultAwaiting {
		t.Errorf("run_result of a held run: %+v", r)
	}
	if got := observe.FromRun(observe.RunFacts{Run: 1, KG: "kg-test-1", Source: "s", Left: ingest.LeftShutdown}); got != nil {
		t.Errorf("a run left for the shutdown gave signals: %+v", got)
	}
}

// [REQ-180] no signal holds text of a source: an id or a detail with a space or a quote is refused, and so is a metric or a resource that the catalog does
// not know.
func TestSignalsHoldNoContent(t *testing.T) {
	base := observe.Signal{KG: "kg", Kind: observe.ResPipeline, ID: "src", Metric: observe.MRunResult, Window: observe.WindowRun, At: epoch}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*observe.Signal){
		"a sentence for a detail":   func(s *observe.Signal) { s.Detail = "host a1 is down" },
		"a quote in the id":         func(s *observe.Signal) { s.ID = "it's" },
		"a metric not in the list":  func(s *observe.Signal) { s.Metric = "cell_value" },
		"a resource the metric has": func(s *observe.Signal) { s.Kind = observe.ResAttribute },
		"another window":            func(s *observe.Signal) { s.Window = observe.WindowVersion },
		"no time":                   func(s *observe.Signal) { s.At = time.Time{} },
	} {
		s := base
		mut(&s)
		if s.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if len(observe.Catalog()) < 20 {
		t.Errorf("the catalog is short: %d", len(observe.Catalog()))
	}
	m := observe.NewMem()
	bad := base
	bad.Detail = "a b"
	if err := m.AppendSignals(context.Background(), []observe.Signal{bad}); err == nil {
		t.Error("the store took a signal that does not pass the catalog")
	}
}

// the store keeps one signal for the key a signal has, so a run told twice leaves one set.
func TestAppendingTwiceKeepsOne(t *testing.T) {
	ctx := context.Background()
	m := observe.NewMem()
	sig := observe.FromRun(succeeded(7, "src_inventory", epoch, report(10, 0)))
	for i := 0; i < 2; i++ {
		if err := m.AppendSignals(ctx, sig); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := m.Signals(ctx, observe.SignalQuery{KG: "kg-test-1", Metrics: []string{observe.MRunResult}})
	if len(got) != 1 {
		t.Errorf("run_result twice: %d rows", len(got))
	}
	latest, _ := m.LatestSignals(ctx, "kg-test-1", observe.MRecordOutcome, observe.ResDataset, observe.WindowRun)
	if len(latest) != 8 {
		t.Errorf("the newest outcome of every dataset and end: %d rows, want 8", len(latest))
	}
}

func newService(t *testing.T, d *defs, clock *kernel.ManualClock) (*observe.Service, *observe.Mem) {
	t.Helper()
	st := observe.NewMem()
	return observe.New(observe.Config{Store: st, Defs: d, KGs: kgs{kg: theKG(t)}, Clock: clock}), st
}

func runDefs() *defs {
	return &defs{g: testGraph(), sources: []observe.SourceInfo{{ID: "src_inventory", Every: time.Hour}, {ID: "src_metrics", Every: time.Hour}}}
}

// [REQ-181] a source that failed is failing and what is made of it is affected by it, down the lineage, with the source as the root cause; what is made of
// another source is not.
func TestHealthFollowsTheLineage(t *testing.T) {
	ctx := context.Background()
	clock := kernel.NewManualClock(epoch)
	svc, _ := newService(t, runDefs(), clock)
	for _, f := range []observe.RunFacts{
		succeeded(1, "src_inventory", epoch.Add(-3*time.Hour), report(10, 0)),
		succeeded(2, "src_metrics", epoch.Add(-10*time.Minute), observe_report("ds_state", 10)),
		failed(3, "src_inventory", epoch.Add(-5*time.Minute)),
	} {
		if err := svc.Record(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	res, err := svc.Evaluate(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	src := healthOf(t, res.Rows, observe.ResSource, "src_inventory")
	if src.State != observe.Failing || len(src.Checks) == 0 || src.Checks[0].Name != observe.CheckRunFailed {
		t.Errorf("the source: %+v", src)
	}
	if len(src.Causes) != 1 || src.Causes[0].ID != "src_inventory" || src.Causes[0].Check != observe.CheckRunFailed {
		t.Errorf("the cause of a source that fails is itself: %+v", src.Causes)
	}
	for _, c := range []struct{ kind, id string }{{observe.ResDataset, "src_inventory/ds_servers"}, {observe.ResFeed, "f_servers"}, {observe.ResObjectType, "Rack"},
		{observe.ResAttribute, "PhysicalServer.name"}, {observe.ResLinkType, "installed_in"}} {
		h := healthOf(t, res.Rows, c.kind, c.id)
		if h.State != observe.AffectedUpstream || h.Own != observe.Healthy {
			t.Errorf("%s %s: state %s, own %s, want affected_upstream over healthy", c.kind, c.id, h.State, h.Own)
		}
		if len(h.Causes) != 1 || h.Causes[0].ID != "src_inventory" {
			t.Errorf("%s %s: causes %+v", c.kind, c.id, h.Causes)
		}
	}
	if h := healthOf(t, res.Rows, observe.ResSource, "src_metrics"); h.State != observe.Healthy {
		t.Errorf("the other source is %s", h.State)
	}
	if h := healthOf(t, res.Rows, observe.ResAttribute, "PhysicalServer.oper_state"); h.State != observe.Healthy {
		t.Errorf("an attribute of the other source is %s", h.State)
	}
	// a type two sources make is affected by the one that fails
	if h := healthOf(t, res.Rows, observe.ResObjectType, "PhysicalServer"); h.State != observe.AffectedUpstream {
		t.Errorf("a type made of a failing source: %s", h.State)
	}
	// the transitions are the ones to a bad state, in the order of the resources, and the store keeps them for the alerts
	if len(res.Transitions) == 0 || res.Transitions[0].From != "" {
		t.Fatalf("transitions: %+v", res.Transitions)
	}
	for _, tr := range res.Transitions {
		if tr.To == observe.Healthy {
			t.Errorf("a resource that appeared healthy is a transition: %+v", tr)
		}
	}
	// a second evaluation of the same facts changes nothing
	again, err := svc.Evaluate(ctx, "main")
	if err != nil || len(again.Transitions) != 0 {
		t.Errorf("the same facts gave transitions: %v %+v", err, again.Transitions)
	}
}

func observe_report(dataset string, records int) ingest.RunReport {
	return ingest.RunReport{Datasets: []ingest.ReportDataset{{Dataset: dataset, Records: records, Coverage: string(ingest.CoverageComplete), Fates: &ingest.ReportFates{Used: records}}},
		Coverage: ingest.ReportCoverage{Complete: 1}}
}

// [REQ-181] a source that has not been read whole for more than twice its period is stale and degraded; a source held by an operator is paused and what is
// made of it is not affected; a source that never ran is unknown, and so is what is made of it; a health that returns to healthy is a transition.
func TestHealthStatesAndTransitions(t *testing.T) {
	ctx := context.Background()
	clock := kernel.NewManualClock(epoch)
	d := runDefs()
	svc, st := newService(t, d, clock)
	res, err := svc.Evaluate(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res.Rows {
		if r.State != observe.Unknown {
			t.Errorf("%s %s has no signal and is %s", r.Kind, r.ID, r.State)
		}
	}
	if len(res.Transitions) != 0 {
		t.Errorf("an unknown resource is no transition: %+v", res.Transitions)
	}
	if err := svc.Record(ctx, succeeded(1, "src_inventory", epoch.Add(-3*time.Hour), report(10, 0))); err != nil {
		t.Fatal(err)
	}
	res, _ = svc.Evaluate(ctx, "main")
	src := healthOf(t, res.Rows, observe.ResSource, "src_inventory")
	if src.State != observe.Degraded || src.Checks[0].Name != observe.CheckStale || src.Checks[0].Observed != 3 {
		t.Errorf("a source read 3 periods ago: %+v", src)
	}
	if h := healthOf(t, res.Rows, observe.ResFeed, "f_racks"); h.State != observe.AffectedUpstream || h.Causes[0].Check != observe.CheckStale {
		t.Errorf("what is made of a stale source: %+v", h)
	}
	if h := healthOf(t, res.Rows, observe.ResSource, "src_metrics"); h.State != observe.Unknown {
		t.Errorf("a source that never ran: %s", h.State)
	}
	fresh := metricsOf(mustSignals(t, st), observe.MFreshnessAge)
	if len(fresh) == 0 || fresh[0].Num != 3*3600 || fresh[0].Den != 3600 {
		t.Errorf("freshness_age: %+v", fresh)
	}
	// a new whole read heals it; the way back is a transition
	if err := svc.Record(ctx, succeeded(2, "src_inventory", epoch, report(10, 0))); err != nil {
		t.Fatal(err)
	}
	res, _ = svc.Evaluate(ctx, "main")
	if healthOf(t, res.Rows, observe.ResSource, "src_inventory").State != observe.Healthy {
		t.Error("a source read whole just now is not healthy")
	}
	back := false
	for _, tr := range res.Transitions {
		if tr.Kind == observe.ResSource && tr.From == observe.Degraded && tr.To == observe.Healthy {
			back = true
		}
	}
	if !back {
		t.Errorf("no transition from degraded to healthy: %+v", res.Transitions)
	}
	if got, _ := st.Transitions(ctx, "kg-test-1", 0, 100); len(got) < 3 || got[0].Seq != 1 {
		t.Errorf("the store keeps the transitions in order: %+v", got)
	}
	// paused: what is made of it is not affected
	d.sources[0].Paused = true
	clock.Advance(10 * time.Hour)
	res, _ = svc.Evaluate(ctx, "main")
	if h := healthOf(t, res.Rows, observe.ResSource, "src_inventory"); h.State != observe.Paused {
		t.Errorf("a source on hold: %s", h.State)
	}
	if h := healthOf(t, res.Rows, observe.ResFeed, "f_racks"); h.State != observe.Healthy {
		t.Errorf("what is made of a paused source: %s", h.State)
	}
}

func mustSignals(t *testing.T, st observe.Store) []observe.Signal {
	t.Helper()
	got, err := st.Signals(context.Background(), observe.SignalQuery{KG: "kg-test-1"})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// [REQ-181] a dataset that read nothing, one that was not read to its end and one whose records do not add up are degraded by their own checks, and
// what is made of them is affected; a held run is degraded when it waits for a first look and failing when a safeguard found the data broken.
func TestOwnChecksOfDatasetsAndHeldRuns(t *testing.T) {
	ctx := context.Background()
	clock := kernel.NewManualClock(epoch)
	svc, _ := newService(t, runDefs(), clock)
	r := report(0, 0)
	r.Datasets[1].Coverage = string(ingest.CoverageIncomplete)
	r.Datasets[1].Fates = &ingest.ReportFates{Used: 4}
	if err := svc.Record(ctx, succeeded(1, "src_inventory", epoch, r)); err != nil {
		t.Fatal(err)
	}
	res, _ := svc.Evaluate(ctx, "main")
	if h := healthOf(t, res.Rows, observe.ResDataset, "src_inventory/ds_servers"); h.State != observe.Degraded || h.Checks[0].Name != observe.CheckNoData {
		t.Errorf("an empty read: %+v", h)
	}
	racks := healthOf(t, res.Rows, observe.ResDataset, "src_inventory/ds_racks")
	names := []string{}
	for _, c := range racks.Checks {
		names = append(names, c.Name)
	}
	if racks.State != observe.Degraded || strings.Join(names, ",") != observe.CheckCaptureIncomplete+","+observe.CheckUnbalanced {
		t.Errorf("an incomplete read that does not add up: %+v", racks)
	}
	if h := healthOf(t, res.Rows, observe.ResFeed, "f_racks"); h.State != observe.AffectedUpstream || h.Causes[0].ID != "src_inventory/ds_racks" {
		t.Errorf("what is made of a bad dataset: %+v", h)
	}
	// a source that waits for a first look is degraded, and one a safeguard stopped is failing
	for _, c := range []struct {
		code  string
		state string
		check string
	}{{ingest.GuardFirstApply, observe.Degraded, observe.CheckApplyHeld}, {ingest.GuardMassLoss, observe.Failing, observe.CheckGuardBlocked}} {
		held := succeeded(2, "src_inventory", epoch.Add(time.Minute), report(10, 0))
		held.Stage, held.Left = "", ingest.LeftAwaiting
		held.Guard = []ingest.GuardReason{{Code: c.code, Stop: true}}
		if err := svc.Record(ctx, held); err != nil {
			t.Fatal(err)
		}
		clock.Advance(time.Minute)
		res, _ = svc.Evaluate(ctx, "main")
		if h := healthOf(t, res.Rows, observe.ResSource, "src_inventory"); h.State != c.state || h.Checks[0].Name != c.check {
			t.Errorf("a run held for %s: %+v", c.code, h)
		}
		held.Run++
		held.Ended = held.Ended.Add(time.Minute)
	}
}

// [REQ-181] the root cause is the one nothing bad is above: a bad dataset under a failing source is affected by the source, with a cause that is the
// source alone.
func TestRootCauseIsTheOneOnTop(t *testing.T) {
	ctx := context.Background()
	clock := kernel.NewManualClock(epoch)
	svc, _ := newService(t, runDefs(), clock)
	if err := svc.Record(ctx, succeeded(1, "src_inventory", epoch.Add(-time.Hour), report(0, 0))); err != nil {
		t.Fatal(err)
	}
	if err := svc.Record(ctx, failed(2, "src_inventory", epoch)); err != nil {
		t.Fatal(err)
	}
	res, _ := svc.Evaluate(ctx, "main")
	ds := healthOf(t, res.Rows, observe.ResDataset, "src_inventory/ds_servers")
	if ds.Own != observe.Degraded || ds.State != observe.Degraded {
		t.Errorf("the dataset's own state: %+v", ds)
	}
	if len(ds.Causes) != 1 || ds.Causes[0].Kind != observe.ResSource {
		t.Errorf("a bad dataset under a failing source has the source for its cause: %+v", ds.Causes)
	}
	feed := healthOf(t, res.Rows, observe.ResFeed, "f_servers")
	if len(feed.Causes) != 1 || feed.Causes[0].Kind != observe.ResSource {
		t.Errorf("the causes of a feed: %+v", feed.Causes)
	}
}

// [REQ-1292] a stream run tells how long its longest-waiting event waited from its receipt to the end of the run, in seconds; a run that applied no events,
// and a run that did not succeed, tell none.
func TestSignalsOfAStreamRunTellTheLagOfItsEvents(t *testing.T) {
	f := succeeded(11, "src_inventory", epoch, report(4, 0))
	f.Stream = &ingest.StreamLag{Events: 4, Max: 5 * time.Second, Mean: 3500 * time.Millisecond}
	sig := observe.FromRun(f)
	lag := metricsOf(sig, observe.MStreamLag)
	if len(lag) != 1 || lag[0].Value != 5 || lag[0].Kind != observe.ResPipeline {
		t.Fatalf("stream_lag_s: %+v", lag)
	}
	if err := lag[0].Validate(); err != nil {
		t.Fatalf("the lag does not pass the catalog: %v", err)
	}
	f.Stream = &ingest.StreamLag{}
	if got := metricsOf(observe.FromRun(f), observe.MStreamLag); len(got) != 0 {
		t.Errorf("a run without events gave a lag: %+v", got)
	}
	if got := metricsOf(observe.FromRun(succeeded(12, "src_inventory", epoch, report(4, 0))), observe.MStreamLag); len(got) != 0 {
		t.Errorf("a batch run gave a lag: %+v", got)
	}
}
