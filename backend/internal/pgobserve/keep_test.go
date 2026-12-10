package pgobserve_test

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/observe"
)

// What the stores forget (ADR-0219): the same checks run on the memory store and on PostgreSQL (migration 0027).

func kept(t *testing.T, st observe.Store) observe.Keeper {
	t.Helper()
	k, ok := st.(observe.Keeper)
	if !ok {
		t.Fatalf("%T does not forget", st)
	}
	return k
}

func health(kg, id string, at time.Time) observe.Health {
	return observe.Health{KG: kg, Kind: observe.ResPipeline, ID: id, State: observe.Failing, Own: observe.Failing, Since: at, Evaluated: at, Set: 1}
}

// [REQ-1284] everything a KG has in the store goes with it (signals, health, transitions and judgements), nothing of another KG goes, and a KG with nothing left
// is not listed any more.
func TestTheRowsOfAKgAreForgotten(t *testing.T) {
	ctx := context.Background()
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			k := kept(t, st)
			s1, s2 := sig(observe.MRunResult, observe.ResPipeline, "src_a", "succeeded", epoch, 1, 1), sig(observe.MRunResult, observe.ResPipeline, "src_a", "succeeded", epoch, 1, 1)
			s2.KG = "kg-2"
			if err := st.AppendSignals(ctx, []observe.Signal{s1, s2}); err != nil {
				t.Fatal(err)
			}
			for _, kg := range []string{"kg-1", "kg-2"} {
				if _, err := st.ReplaceHealth(ctx, kg, []observe.Health{health(kg, "src_a", epoch)}, epoch); err != nil {
					t.Fatal(err)
				}
			}
			if err := st.AppendJudgements(ctx, []observe.Judgement{{KG: "kg-1", Objective: "ob", At: epoch, Outcome: observe.Met}, {KG: "kg-2", Objective: "ob", At: epoch, Outcome: observe.Met}}); err != nil {
				t.Fatal(err)
			}
			if got, err := k.KGsKept(ctx); err != nil || len(got) != 2 || got[0] != "kg-1" || got[1] != "kg-2" {
				t.Fatalf("the KGs that are kept: %v %v", got, err)
			}
			n, err := k.ForgetKG(ctx, "kg-1")
			if err != nil || n != 4 {
				t.Fatalf("a KG with a signal, a health row, a transition and a judgement: %d removed, %v", n, err)
			}
			if got, _ := k.KGsKept(ctx); len(got) != 1 || got[0] != "kg-2" {
				t.Errorf("after: %v", got)
			}
			if rows, _ := st.Health(ctx, "kg-2"); len(rows) != 1 {
				t.Errorf("the health of the other KG: %v", rows)
			}
			if rows, _ := st.Signals(ctx, observe.SignalQuery{KG: "kg-2"}); len(rows) != 1 {
				t.Errorf("the signals of the other KG: %v", rows)
			}
			if n, err := k.ForgetKG(ctx, "kg-1"); err != nil || n != 0 {
				t.Errorf("forgetting again: %d %v", n, err)
			}
		})
	}
}

// [REQ-1284] the rows that are older than the retention go, each kind by its own age (the points of a version longer than the points of a run), a transition the
// alerts have not done stays whatever its age, and a number that was used is not used again after the rows are gone.
func TestOldRowsAreForgotten(t *testing.T) {
	ctx := context.Background()
	keep := observe.Retention{Signals: 10 * 24 * time.Hour, Quality: 30 * 24 * time.Hour, Judgements: 30 * 24 * time.Hour, Transitions: 20 * 24 * time.Hour}
	now := epoch.Add(100 * 24 * time.Hour)
	day := func(n int) time.Time { return now.Add(-time.Duration(n) * 24 * time.Hour) }
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			k := kept(t, st)
			run := func(at time.Time, r int64) observe.Signal {
				return sig(observe.MRunResult, observe.ResPipeline, "src_a", "succeeded", at, r, 1)
			}
			ver := func(at time.Time, seq int64) observe.Signal {
				s := sig(observe.MAttributeFill, observe.ResAttribute, "Rack.name", "", at, 0, 9)
				s.Seq, s.Version = seq, "ver"
				return s
			}
			if err := st.AppendSignals(ctx, []observe.Signal{run(day(20), 1), run(day(5), 2), ver(day(20), 10), ver(day(40), 11)}); err != nil {
				t.Fatal(err)
			}
			// two transitions: the state goes bad and comes back, each at its age
			if _, err := st.ReplaceHealth(ctx, "kg-1", []observe.Health{health("kg-1", "src_a", day(60))}, day(60)); err != nil {
				t.Fatal(err)
			}
			ok := health("kg-1", "src_a", day(50))
			ok.State, ok.Own = observe.Healthy, observe.Healthy
			if _, err := st.ReplaceHealth(ctx, "kg-1", []observe.Health{ok}, day(50)); err != nil {
				t.Fatal(err)
			}
			if err := st.AppendJudgements(ctx, []observe.Judgement{{KG: "kg-1", Objective: "ob", At: day(45), Outcome: observe.Met}, {KG: "kg-1", Objective: "ob", At: day(2), Outcome: observe.Met}}); err != nil {
				t.Fatal(err)
			}
			all, _ := st.Transitions(ctx, "kg-1", 0, 10)
			if len(all) != 2 {
				t.Fatalf("the transitions made: %v", all)
			}
			// the alerts have done the first one only
			n, more, err := k.Prune(ctx, now, keep, all[0].Seq)
			if err != nil || more {
				t.Fatalf("%v more %v", err, more)
			}
			if n != 1+1+1+1 { // a run point, a version point, a transition, a judgement
				t.Errorf("%d rows removed, want 4", n)
			}
			left, _ := st.Signals(ctx, observe.SignalQuery{KG: "kg-1"})
			if len(left) != 2 {
				t.Errorf("the signals left: %v", left)
			}
			if tr, _ := st.Transitions(ctx, "kg-1", 0, 10); len(tr) != 1 || tr[0].Seq != all[1].Seq {
				t.Errorf("the transition the alerts have not done stays: %v", tr)
			}
			if js, _ := st.Judgements(ctx, "kg-1", "ob", time.Time{}); len(js) != 1 {
				t.Errorf("the judgements left: %v", js)
			}
			// every row is old now and the alerts have done all: the transition goes too, and a new one gets a number that was not used
			if n, _, err := k.Prune(ctx, now.Add(400*24*time.Hour), keep, all[1].Seq); err != nil || n == 0 {
				t.Fatalf("%d %v", n, err)
			}
			if tr, _ := st.Transitions(ctx, "kg-1", 0, 10); len(tr) != 0 {
				t.Errorf("transitions left: %v", tr)
			}
			bad := health("kg-1", "src_a", now)
			if _, err := st.ReplaceHealth(ctx, "kg-1", []observe.Health{bad}, now); err != nil {
				t.Fatal(err)
			}
			if tr, _ := st.Transitions(ctx, "kg-1", 0, 10); len(tr) != 1 || tr[0].Seq <= all[1].Seq {
				t.Errorf("the number of a new transition after the old ones went: %v (the last was %d)", tr, all[1].Seq)
			}
		})
	}
}

// [REQ-1284] a table that holds more rows than a batch is forgotten whole, by more than one batch, for a KG and by age.
func TestMoreThanOneBatchIsForgotten(t *testing.T) {
	ctx := context.Background()
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			k := kept(t, st)
			const rows = 25000
			var all []observe.Signal
			for i := 0; i < rows; i++ {
				all = append(all, sig(observe.MRunResult, observe.ResPipeline, "src_a", "succeeded", epoch, int64(i+1), 1))
			}
			for lo := 0; lo < rows; lo += 5000 {
				if err := st.AppendSignals(ctx, all[lo:lo+5000]); err != nil {
					t.Fatal(err)
				}
			}
			n, more, err := k.Prune(ctx, epoch.Add(200*24*time.Hour), observe.DefaultRetention, 0)
			if err != nil || n != rows {
				t.Fatalf("by age: %d %v %v", n, more, err)
			}
			if err := st.AppendSignals(ctx, all[:5000]); err != nil {
				t.Fatal(err)
			}
			if n, err := k.ForgetKG(ctx, "kg-1"); err != nil || n != 5000 {
				t.Fatalf("by KG: %d %v", n, err)
			}
		})
	}
}
