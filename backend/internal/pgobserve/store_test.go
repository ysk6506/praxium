package pgobserve_test

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgobserve"
)

// The same checks run on the memory store of core.observe and on PostgreSQL (migration 0023): what the one keeps, the other keeps the same way.

var epoch = time.Date(2026, 12, 1, 8, 0, 0, 123456789, time.UTC)

func stores(t *testing.T) map[string]observe.Store {
	t.Helper()
	out := map[string]observe.Store{"memory": observe.NewMem()}
	if pool := pgconn.NewTestPool(t); pool != nil {
		out["postgres"] = pgobserve.New(pool)
	}
	return out
}

func sig(metric, kind, id, detail string, at time.Time, run int64, v float64) observe.Signal {
	w := observe.WindowRun
	if m, ok := observe.MetricByName(metric); ok {
		w = m.Window
	}
	return observe.Signal{KG: "kg-1", Kind: kind, ID: id, Detail: detail, Metric: metric, Window: w, At: at, Run: run, Value: v, Num: int64(v), Den: 10, Set: 3}
}

// [REQ-180] the signals are kept under their key (a run told twice leaves one), read by their filters in the order of time, and the newest of every
// resource and detail is found by one read.
func TestSignalsAreKept(t *testing.T) {
	ctx := context.Background()
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			rows := []observe.Signal{
				sig(observe.MRunResult, observe.ResPipeline, "src_a", "succeeded", epoch, 1, 1),
				sig(observe.MRunResult, observe.ResPipeline, "src_a", "succeeded", epoch.Add(time.Hour), 2, 1),
				sig(observe.MRunResult, observe.ResPipeline, "src_a", "failed", epoch.Add(2*time.Hour), 3, 1),
				sig(observe.MRecordOutcome, observe.ResDataset, "src_a/ds", "problem", epoch.Add(time.Hour), 2, 4),
				sig(observe.MAttributeFill, observe.ResAttribute, "Rack.name", "", epoch.Add(time.Hour), 0, 9),
			}
			rows[4].Seq, rows[4].Version = 42, "ver-1"
			for i := 0; i < 2; i++ {
				if err := st.AppendSignals(ctx, rows); err != nil {
					t.Fatal(err)
				}
			}
			all, err := st.Signals(ctx, observe.SignalQuery{KG: "kg-1"})
			if err != nil || len(all) != 5 {
				t.Fatalf("%v %d rows, want 5 after two appends", err, len(all))
			}
			if !all[0].At.Equal(epoch.Truncate(time.Microsecond)) {
				t.Errorf("the time is kept to the microsecond: %v", all[0].At)
			}
			newest, _ := st.Signals(ctx, observe.SignalQuery{KG: "kg-1", Metrics: []string{observe.MRunResult}, Newest: true, Limit: 2})
			if len(newest) != 2 || newest[0].Detail != "failed" || newest[1].Run != 2 {
				t.Errorf("newest first with a limit: %+v", newest)
			}
			if got, _ := st.Signals(ctx, observe.SignalQuery{KG: "kg-1", Seq: 42}); len(got) != 1 || got[0].Version != "ver-1" || got[0].Value != 9 {
				t.Errorf("a point of a change number: %+v", got)
			}
			if got, _ := st.Signals(ctx, observe.SignalQuery{KG: "kg-1", Since: epoch.Add(90 * time.Minute)}); len(got) != 1 || got[0].Run != 3 {
				t.Errorf("since: %+v", got)
			}
			if got, _ := st.Signals(ctx, observe.SignalQuery{KG: "kg-2"}); len(got) != 0 {
				t.Errorf("another KG: %+v", got)
			}
			latest, err := st.LatestSignals(ctx, "kg-1", observe.MRunResult, observe.ResPipeline, observe.WindowRun)
			if err != nil || len(latest) != 2 || latest[0].Detail != "succeeded" || latest[1].Detail != "failed" || latest[0].Run != 2 {
				t.Errorf("the newest of each detail: %v %+v", err, latest)
			}
			if err := st.AppendSignals(ctx, []observe.Signal{{KG: "kg-1", Kind: observe.ResPipeline, ID: "x y", Metric: observe.MRunResult, Window: observe.WindowRun, At: epoch}}); err == nil {
				t.Error("a signal that is not a plain id was kept")
			}
		})
	}
}

func row(kind, id, state string, causes ...observe.CauseRef) observe.Health {
	if causes == nil {
		causes = []observe.CauseRef{}
	}
	own := state
	if own == observe.AffectedUpstream {
		own = observe.Healthy
	}
	return observe.Health{Kind: kind, ID: id, State: state, Own: own, Checks: []observe.Check{{Name: "stale", State: state, Observed: 3, Threshold: 2}}, Causes: causes, Set: 3}
}

// [REQ-181] the health of a KG is replaced as a whole, a state keeps the time it began, and every change of state is a transition with a number the alerts
// read after.
func TestHealthAndItsTransitions(t *testing.T) {
	ctx := context.Background()
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			cause := observe.CauseRef{Kind: observe.ResSource, ID: "src_a", Check: "run_failed", State: observe.Failing}
			t1, t2, t3 := epoch, epoch.Add(time.Hour), epoch.Add(2*time.Hour)
			first, err := st.ReplaceHealth(ctx, "kg-1", []observe.Health{row("source", "src_a", observe.Failing, cause), row("feed", "f1", observe.AffectedUpstream, cause), row("object_type", "Rack", observe.Healthy)}, t1)
			if err != nil || len(first) != 2 || first[0].Kind != "feed" || first[0].From != "" || first[0].Seq == 0 || first[1].Seq <= first[0].Seq {
				t.Fatalf("the first evaluation: %v %+v", err, first)
			}
			second, err := st.ReplaceHealth(ctx, "kg-1", []observe.Health{row("source", "src_a", observe.Failing, cause), row("feed", "f1", observe.Healthy), row("object_type", "Rack", observe.Healthy)}, t2)
			if err != nil || len(second) != 1 || second[0].ID != "f1" || second[0].From != observe.AffectedUpstream || second[0].To != observe.Healthy {
				t.Fatalf("the second: %v %+v", err, second)
			}
			rows, err := st.Health(ctx, "kg-1")
			if err != nil || len(rows) != 3 {
				t.Fatalf("%v %d", err, len(rows))
			}
			byID := map[string]observe.Health{}
			for _, r := range rows {
				byID[r.ID] = r
			}
			if s := byID["src_a"]; !s.Since.Equal(t1.Truncate(time.Microsecond)) || !s.Evaluated.Equal(t2.Truncate(time.Microsecond)) || len(s.Checks) != 1 || s.Checks[0].Threshold != 2 || len(s.Causes) != 1 {
				t.Errorf("a state that stayed keeps its start: %+v", s)
			}
			if f := byID["f1"]; !f.Since.Equal(t2.Truncate(time.Microsecond)) || len(f.Causes) != 0 || f.Causes == nil {
				t.Errorf("a state that changed starts again: %+v", f)
			}
			// a resource that is no more in the lineage leaves
			if _, err := st.ReplaceHealth(ctx, "kg-1", []observe.Health{row("source", "src_a", observe.Healthy)}, t3); err != nil {
				t.Fatal(err)
			}
			if rows, _ := st.Health(ctx, "kg-1"); len(rows) != 1 {
				t.Errorf("a resource that left: %d rows", len(rows))
			}
			if other, _ := st.Health(ctx, "kg-2"); len(other) != 0 {
				t.Errorf("another KG: %d", len(other))
			}
			all, _ := st.Transitions(ctx, "kg-1", 0, 100)
			if len(all) != 4 || all[3].From != observe.Failing || all[3].To != observe.Healthy {
				t.Fatalf("the transitions in order: %+v", all)
			}
			if after, _ := st.Transitions(ctx, "kg-1", all[2].Seq, 100); len(after) != 1 || after[0].Seq != all[3].Seq {
				t.Errorf("after a number: %+v", after)
			}
			if lim, _ := st.Transitions(ctx, "", 0, 1); len(lim) != 1 {
				t.Errorf("a limit over every KG: %+v", lim)
			}
		})
	}
}

// [REQ-182] the judgements of an objective are kept in time order and read from a time on; one at the same moment is replaced.
func TestJudgementsAreKept(t *testing.T) {
	ctx := context.Background()
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			rows := []observe.Judgement{
				{KG: "kg-1", Objective: "o1", At: epoch.Add(time.Hour), Outcome: observe.Missed, Observed: 9},
				{KG: "kg-1", Objective: "o1", At: epoch, Outcome: observe.Met, Observed: 1},
				{KG: "kg-1", Objective: "o2", At: epoch, Outcome: observe.Unjudged},
			}
			if err := st.AppendJudgements(ctx, rows); err != nil {
				t.Fatal(err)
			}
			if err := st.AppendJudgements(ctx, []observe.Judgement{{KG: "kg-1", Objective: "o2", At: epoch, Outcome: observe.Met, Observed: 2}}); err != nil {
				t.Fatal(err)
			}
			got, err := st.Judgements(ctx, "kg-1", "o1", epoch)
			if err != nil || len(got) != 2 || got[0].Outcome != observe.Met || got[1].Outcome != observe.Missed {
				t.Fatalf("%v %+v", err, got)
			}
			if got, _ := st.Judgements(ctx, "kg-1", "", epoch.Add(30*time.Minute)); len(got) != 1 {
				t.Errorf("from a time: %+v", got)
			}
			if all, _ := st.Judgements(ctx, "kg-1", "", epoch); len(all) != 3 {
				t.Errorf("every objective: %+v", all)
			} else if all[0].Objective == "o2" && all[0].Outcome != observe.Met {
				t.Errorf("a judgement at the same moment is replaced: %+v", all)
			}
		})
	}
}
