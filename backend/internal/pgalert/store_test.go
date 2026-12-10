package pgalert_test

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/pgalert"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The same checks run on the memory store of core.alert and on PostgreSQL (the alerts migration): what the one keeps, the other keeps the same way.

var epoch = time.Date(2026, 12, 1, 8, 0, 0, 123456789, time.UTC)

const kg = "kg-1"

func stores(t *testing.T) map[string]alert.Store {
	t.Helper()
	out := map[string]alert.Store{"memory": alert.NewMem()}
	if pool := pgconn.NewTestPool(t); pool != nil {
		out["postgres"] = pgalert.New(pool)
	}
	return out
}

func opening(id string, n int, at time.Time) alert.Opening {
	return alert.Opening{KG: kg, RootKind: "source", RootID: "src", Occurrence: alert.Occurrence{IssueID: id, Recurrence: n, OpenedAt: at, Severity: "critical", RuleID: "default-run-failed", Route: "default", Check: "run_failed"}}
}

func delivery(id string, n int, event string, at time.Time) alert.Delivery {
	return alert.Delivery{Key: alert.DeliveryKey(id, n, event, "default"), KG: kg, IssueID: id, Recurrence: n, Event: event, Route: "default", State: alert.DeliveryPending, NextAt: at, CreatedAt: at, Body: []byte(`{"type":"` + event + `"}`)}
}

// [REQ-1240] a change is kept whole: the issue, its occurrence, what is under it, the hand-over and the cursor come together, a key that was made is not made
// again, and a recurrence is the next occurrence of the same issue.
func TestChangeIsKeptWhole(t *testing.T) {
	ctx := context.Background()
	id := alert.IssueID(kg, "source", "src")
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			if _, have, err := st.Cursor(ctx); err != nil || have {
				t.Fatalf("no cursor at first: %v %v", have, err)
			}
			ch := alert.Change{Cursor: 7, SetCursor: true, Opened: []alert.Opening{opening(id, 1, epoch)},
				Add:        []alert.Member{{IssueID: id, Kind: "source", ID: "src", State: "failing"}, {IssueID: id, Kind: "object_type", ID: "Server", State: "affected_upstream"}},
				Deliveries: []alert.Delivery{delivery(id, 1, alert.EventOpened, epoch)}}
			if err := st.Apply(ctx, ch); err != nil {
				t.Fatal(err)
			}
			// a second apply of the same opening is a replay that the cursor prevents: the store refuses it whole and makes no second delivery
			if err := st.Apply(ctx, ch); err == nil {
				t.Error("a replay of an opening was kept")
			}
			if cur, have, _ := st.Cursor(ctx); !have || cur != 7 {
				t.Errorf("cursor %d %v", cur, have)
			}
			is, found, err := st.Issue(ctx, id)
			if err != nil || !found || is.State != alert.StateOpen || is.Recurrence != 1 || is.Severity != "critical" || !is.FirstOpened.Equal(epoch.Truncate(time.Microsecond)) {
				t.Fatalf("issue: %+v %v %v", is, found, err)
			}
			if of, _ := st.IssuesOfMember(ctx, kg, "object_type", "Server"); len(of) != 1 || of[0] != id {
				t.Errorf("the issues of a member: %v", of)
			}
			if of, _ := st.IssuesOfMember(ctx, "kg-2", "object_type", "Server"); len(of) != 0 {
				t.Errorf("another KG has none: %v", of)
			}
			if ds, _ := st.Deliveries(ctx, id); len(ds) != 1 {
				t.Errorf("one delivery: %d", len(ds))
			}
			if err := st.Apply(ctx, alert.Change{Deliveries: []alert.Delivery{delivery(id, 1, alert.EventOpened, epoch)}}); err != nil {
				t.Fatal(err)
			}
			if ds, _ := st.Deliveries(ctx, id); len(ds) != 1 {
				t.Errorf("a key is made once: %d", len(ds))
			}
			if err := st.Apply(ctx, alert.Change{Checks: []alert.CheckUpdate{{IssueID: id, Recurrence: 1, Check: "stale"}}}); err != nil {
				t.Fatal(err)
			}
			end := epoch.Add(time.Hour)
			if err := st.Apply(ctx, alert.Change{Resolved: []alert.Resolution{{IssueID: id, Recurrence: 1, At: end}}, Drop: []alert.Member{{IssueID: id, Kind: "source", ID: "src"}}}); err != nil {
				t.Fatal(err)
			}
			if m, _ := st.Members(ctx, id); len(m) != 0 {
				t.Errorf("a resolved issue has nothing under it: %+v", m)
			}
			is, _, _ = st.Issue(ctx, id)
			if is.State != alert.StateResolved || is.ResolvedAt == nil || !is.ResolvedAt.Equal(end.Truncate(time.Microsecond)) || is.Check != "stale" {
				t.Errorf("resolved: %+v", is)
			}
			if err := st.Apply(ctx, alert.Change{Opened: []alert.Opening{opening(id, 2, end.Add(time.Hour))}}); err != nil {
				t.Fatal(err)
			}
			occ, _ := st.Occurrences(ctx, id)
			is, _, _ = st.Issue(ctx, id)
			if len(occ) != 2 || is.Recurrence != 2 || is.State != alert.StateOpen || is.ResolvedAt != nil || !is.FirstOpened.Equal(epoch.Truncate(time.Microsecond)) {
				t.Errorf("the recurrence is the next occurrence of the same issue: %+v %+v", is, occ)
			}
			if list, _ := st.Issues(ctx, alert.IssueQuery{KG: kg, State: alert.StateOpen}); len(list) != 1 {
				t.Errorf("the open issues: %d", len(list))
			}
			if list, _ := st.Issues(ctx, alert.IssueQuery{KG: "kg-2"}); len(list) != 0 {
				t.Errorf("another KG has none: %d", len(list))
			}
		})
	}
}

// [REQ-1243] an ack is of the open occurrence and is kept once; a silence holds for its time, the next one takes the place of the one before, and ending it
// ends it.
func TestAckAndSilence(t *testing.T) {
	ctx := context.Background()
	id := alert.IssueID(kg, "source", "src")
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			if _, _, err := st.Acknowledge(ctx, id, "ada", epoch); !alert.IsNotOpen(err) {
				t.Fatalf("an issue that is not there is not open: %v", err)
			}
			if err := st.Apply(ctx, alert.Change{Opened: []alert.Opening{opening(id, 1, epoch)}}); err != nil {
				t.Fatal(err)
			}
			occ, changed, err := st.Acknowledge(ctx, id, "ada", epoch.Add(time.Minute))
			if err != nil || !changed || occ.AckedBy != "ada" || occ.AckedAt == nil {
				t.Fatalf("ack: %+v %v %v", occ, changed, err)
			}
			if occ, changed, _ = st.Acknowledge(ctx, id, "grace", epoch.Add(time.Hour)); changed || occ.AckedBy != "ada" {
				t.Errorf("a second ack: %+v %v", occ, changed)
			}
			s1, err := st.Silence(ctx, alert.Silence{IssueID: id, From: epoch, Until: epoch.Add(time.Hour), By: "ada", Reason: "work"})
			if err != nil || s1.ID == 0 {
				t.Fatal(err)
			}
			if _, ok, _ := st.ActiveSilence(ctx, id, epoch.Add(30*time.Minute)); !ok {
				t.Error("held inside the time")
			}
			if _, ok, _ := st.ActiveSilence(ctx, id, epoch.Add(2*time.Hour)); ok {
				t.Error("not held after the time")
			}
			s2, _ := st.Silence(ctx, alert.Silence{IssueID: id, From: epoch.Add(10 * time.Minute), Until: epoch.Add(3 * time.Hour), By: "grace"})
			if got, ok, _ := st.ActiveSilence(ctx, id, epoch.Add(20*time.Minute)); !ok || got.ID != s2.ID {
				t.Errorf("the next silence holds: %+v", got)
			}
			all, _ := st.Silences(ctx, id)
			if len(all) != 2 || all[0].EndedAt == nil || all[0].EndedBy != "grace" || all[1].EndedAt != nil {
				t.Errorf("the one before ended: %+v", all)
			}
			if ended, _ := st.EndSilence(ctx, id, "ada", epoch.Add(30*time.Minute)); !ended {
				t.Error("ended")
			}
			if _, ok, _ := st.ActiveSilence(ctx, id, epoch.Add(31*time.Minute)); ok {
				t.Error("not held once ended")
			}
			if ended, _ := st.EndSilence(ctx, id, "ada", epoch.Add(32*time.Minute)); ended {
				t.Error("nothing to end")
			}
		})
	}
}

// [REQ-1241] what is due is the pending and the failed whose time came, oldest first; a try is kept with its count, its code and its next time; a beat is kept
// with its last good one.
func TestDeliveriesAndBeats(t *testing.T) {
	ctx := context.Background()
	id := alert.IssueID(kg, "source", "src")
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			if err := st.Apply(ctx, alert.Change{Opened: []alert.Opening{opening(id, 1, epoch)},
				Deliveries: []alert.Delivery{delivery(id, 1, alert.EventOpened, epoch), delivery(id, 1, alert.EventResolved, epoch.Add(time.Hour))}}); err != nil {
				t.Fatal(err)
			}
			due, _ := st.DueDeliveries(ctx, epoch.Add(time.Minute), 10)
			if len(due) != 1 || due[0].Event != alert.EventOpened || string(due[0].Body) != `{"type":"issue_opened"}` {
				t.Fatalf("due: %+v", due)
			}
			if err := st.FinishDelivery(ctx, due[0].ID, alert.Result{State: alert.DeliveryFailed, Attempts: 1, At: epoch.Add(time.Minute), NextAt: epoch.Add(2 * time.Minute), Error: "connect"}); err != nil {
				t.Fatal(err)
			}
			if due, _ = st.DueDeliveries(ctx, epoch.Add(time.Minute), 10); len(due) != 0 {
				t.Errorf("not due before its time: %+v", due)
			}
			due, _ = st.DueDeliveries(ctx, epoch.Add(3*time.Hour), 10)
			if len(due) != 2 || due[0].Attempts != 1 || due[0].LastError != "connect" || due[0].State != alert.DeliveryFailed {
				t.Fatalf("both due, the failed with its count: %+v", due)
			}
			if err := st.FinishDelivery(ctx, due[0].ID, alert.Result{State: alert.DeliverySent, Attempts: 2, At: epoch.Add(4 * time.Hour)}); err != nil {
				t.Fatal(err)
			}
			if all, _ := st.Deliveries(ctx, id); all[0].State != alert.DeliverySent || all[0].SentAt == nil || all[0].LastError != "" {
				t.Errorf("sent: %+v", all[0])
			}

			if err := st.RecordBeat(ctx, "oncall", epoch, true, ""); err != nil {
				t.Fatal(err)
			}
			_ = st.RecordBeat(ctx, "oncall", epoch.Add(time.Minute), false, "connect")
			_ = st.RecordBeat(ctx, "oncall", epoch.Add(2*time.Minute), false, "timeout")
			beats, _ := st.Beats(ctx)
			if len(beats) != 1 || beats[0].Failures != 2 || beats[0].LastError != "timeout" || beats[0].LastOKAt == nil || !beats[0].LastOKAt.Equal(epoch.Truncate(time.Microsecond)) {
				t.Errorf("beats: %+v", beats)
			}
		})
	}
}

// restartRig is the alerts over a store, and the store of the health they read, which a test moves by hand. A restart is a new service over the same two.
type restartRig struct {
	obs   *observe.Mem
	clock *kernel.ManualClock
	got   int
}

type counter struct{ n *int }

func (c counter) Publish(alert.Notice) { *c.n++ }

func (r *restartRig) service(st alert.Store) *alert.Service {
	return alert.New(alert.Config{Store: st, Health: r.obs, Publisher: counter{&r.got}, Clock: r.clock})
}

func (r *restartRig) judge(t *testing.T, rows ...observe.Health) {
	t.Helper()
	r.clock.Advance(time.Minute)
	if _, err := r.obs.ReplaceHealth(context.Background(), kg, rows, r.clock.Now()); err != nil {
		t.Fatal(err)
	}
}

// [REQ-1240] the cursor and the issues are on PostgreSQL: a server that is restarted (a new service over the same database and the same transitions) goes on
// from the cursor, so a transition that was done is not done again, one that came meanwhile is not missed, and the issue it comes to is the same issue.
func TestRestartGoesOnFromTheCursor(t *testing.T) {
	ctx := context.Background()
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			r := &restartRig{obs: observe.NewMem(), clock: kernel.NewManualClock(epoch)}
			src := observe.Health{Kind: "source", ID: "src", State: "failing", Own: "failing", Causes: []observe.CauseRef{{Kind: "source", ID: "src", Check: "run_failed", State: "failing"}}}
			dep := observe.Health{Kind: "object_type", ID: "T", State: "affected_upstream", Own: "healthy", Causes: src.Causes}
			ok := []observe.Health{{Kind: "source", ID: "src", State: "healthy", Own: "healthy"}, {Kind: "object_type", ID: "T", State: "healthy", Own: "healthy"}}

			r.judge(t, ok...)
			first := r.service(st)
			if _, err := first.Step(ctx); err != nil {
				t.Fatal(err)
			}
			r.judge(t, src, dep)
			if _, err := first.Step(ctx); err != nil {
				t.Fatal(err)
			}
			if r.got != 1 {
				t.Fatalf("opened once: %d", r.got)
			}
			// the server goes down; the source mends while it is down
			r.judge(t, ok...)
			second := r.service(st)
			if _, err := second.Step(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := second.Step(ctx); err != nil {
				t.Fatal(err)
			}
			is, found, _ := st.Issue(ctx, alert.IssueID(kg, "source", "src"))
			if !found || is.State != alert.StateResolved || is.Recurrence != 1 {
				t.Fatalf("what came while it was down is done: %+v", is)
			}
			if r.got != 2 {
				t.Errorf("the opening is not told again and the resolution is told once: %d", r.got)
			}
			// and again after another restart: it comes back as the same issue
			r.judge(t, src, dep)
			third := r.service(st)
			if _, err := third.Step(ctx); err != nil {
				t.Fatal(err)
			}
			is, _, _ = st.Issue(ctx, alert.IssueID(kg, "source", "src"))
			if is.Recurrence != 2 || is.State != alert.StateOpen || r.got != 3 {
				t.Errorf("recurrence 2 of the same issue: %+v %d", is, r.got)
			}
			if m, _ := st.Members(ctx, is.ID); len(m) != 2 {
				t.Errorf("members: %+v", m)
			}
		})
	}
}
