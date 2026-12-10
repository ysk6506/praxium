package alert_test

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// healthyAll is the evaluation where nothing is wrong, in the resources of these tests.
func healthyAll() []observe.Health {
	return []observe.Health{good("source", "src"), good("dataset", "src/ds"), good("feed", "f"), good("object_type", "Server")}
}

// brokenSource is the evaluation where the source failed and what depends on it is affected.
func brokenSource() []observe.Health {
	c := cause("source", "src", "run_failed", "failing")
	return []observe.Health{bad("source", "src", "failing", "run_failed"), under("dataset", "src/ds", c), under("feed", "f", c), under("object_type", "Server", c)}
}

// [REQ-184] the alerts of one root cause are one issue, whatever depends on it: a source that fails and the dataset, the feed and the type under it make one
// issue with the source as its root and the four as its members, one event, and one hand-over to the route of the rule.
func TestOneRootCauseIsOneIssue(t *testing.T) {
	r := newRig(t, alert.NewMem())
	r.judge(healthyAll()...)
	r.step()
	if len(r.issues()) != 0 {
		t.Fatal("a healthy KG has no issue")
	}
	r.judge(brokenSource()...)
	r.step()
	is := r.onlyIssue()
	if is.ID != alert.IssueID(kg, "source", "src") || is.RootKind != "source" || is.RootID != "src" || is.State != alert.StateOpen || is.Recurrence != 1 {
		t.Fatalf("the issue is not the one of the source: %+v", is)
	}
	if is.RuleID != "default-run-failed" || is.Severity != alert.SevCritical || is.Check != "run_failed" || is.Route != "default" {
		t.Errorf("the rule that matched run_failed is the product's, critical, to the default route: %+v", is.Occurrence)
	}
	members, _ := r.st.Members(r.ctx, is.ID)
	if len(members) != 4 {
		t.Errorf("the source and the three under it are the members: %+v", members)
	}
	if got := r.pub.events(); len(got) != 1 || got[0] != alert.EventOpened {
		t.Errorf("one event of an opened issue is told: %v", got)
	}
	r.step()
	if got := r.send.messages(alert.EventOpened); len(got) != 1 || got[0].Key != alert.DeliveryKey(is.ID, 1, alert.EventOpened, "default") {
		t.Errorf("one hand-over, with the key of the alert: %+v", got)
	}
}

// [REQ-548] a root cause that is resolved and comes back is the same issue_id with the next recurrence number, and each time it is told once.
func TestRecurrenceKeepsTheIssueID(t *testing.T) {
	r := newRig(t, alert.NewMem())
	r.judge(brokenSource()...)
	r.step()
	first := r.onlyIssue()
	r.judge(healthyAll()...)
	r.step()
	if got := r.onlyIssue(); got.State != alert.StateResolved || got.ResolvedAt == nil {
		t.Fatalf("what is not bad any more resolves the issue: %+v", got)
	}
	if m, _ := r.st.Members(r.ctx, first.ID); len(m) != 0 {
		t.Errorf("a resolved issue has nothing under it: %+v", m)
	}
	r.judge(brokenSource()...)
	r.step()
	again := r.onlyIssue()
	if again.ID != first.ID || again.Recurrence != 2 || again.State != alert.StateOpen {
		t.Fatalf("the same issue comes back as recurrence 2: %+v", again)
	}
	occ, _ := r.st.Occurrences(r.ctx, first.ID)
	if len(occ) != 2 || occ[0].ResolvedAt == nil || occ[1].ResolvedAt != nil {
		t.Errorf("each recurrence is kept: %+v", occ)
	}
	want := []string{alert.EventOpened, alert.EventResolved, alert.EventRecurred}
	got := r.pub.events()
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("events %v, want %v", got, want)
	}
	r.step()
	keys := map[string]bool{}
	for _, d := range mustDeliveries(t, r, first.ID) {
		keys[d.Key] = true
	}
	if len(keys) != 3 {
		t.Errorf("three alerts have three keys: %v", keys)
	}
	if other := alert.IssueID("kg-2", "source", "src"); other == first.ID {
		t.Error("the same root cause in another KG is another issue")
	}
}

func mustDeliveries(t *testing.T, r *rig, id string) []alert.Delivery {
	t.Helper()
	list, err := r.st.Deliveries(r.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// [REQ-1240] the cursor goes with what a transition made: a store that fails leaves the transition to be done again exactly once, and a restart (a new
// service over the same store) goes on from the cursor without missing a transition or making an alert twice.
func TestCursorSurvivesFailureAndRestart(t *testing.T) {
	inner := alert.NewMem()
	f := &failing{Store: inner}
	r := newRig(t, f)
	r.judge(healthyAll()...)
	r.step()
	r.judge(brokenSource()...)
	f.down = true
	if _, err := r.svc.Step(r.ctx); err == nil {
		t.Fatal("a store that is down fails the step")
	}
	if len(r.issues()) != 0 || len(r.pub.all()) != 0 {
		t.Fatal("nothing of a failed change is kept or told")
	}
	f.down = false
	r.step()
	r.step()
	is := r.onlyIssue()
	if got := r.pub.events(); len(got) != 1 {
		t.Fatalf("the transition is done once: %v", got)
	}
	cur, have, _ := inner.Cursor(r.ctx)
	if !have || cur == 0 {
		t.Fatalf("the cursor moved: %d %v", cur, have)
	}
	// restart: a new service, the same stores
	r.svc = r.service(f)
	r.step()
	r.judge(healthyAll()...)
	r.svc = r.service(f)
	r.step()
	if got := r.onlyIssue(); got.ID != is.ID || got.State != alert.StateResolved {
		t.Fatalf("after a restart what came next is done: %+v", got)
	}
	if got := r.pub.events(); len(got) != 2 || got[0] != alert.EventOpened || got[1] != alert.EventResolved {
		t.Errorf("nothing twice, nothing missed: %v", got)
	}
	if n := len(mustDeliveries(t, r, is.ID)); n != 2 {
		t.Errorf("two alerts were made: %d", n)
	}
}

// [REQ-1240] the first run of the alerts does not tell the history of the health as alerts: what was bad and is not any more is not told, and what is bad
// now is an issue from the health as it is.
func TestFirstRunBeginsFromTheHealthNow(t *testing.T) {
	r := newRig(t, alert.NewMem())
	r.judge(brokenSource()...)
	r.judge(healthyAll()...) // history: a source that failed and was mended before the alerts ran
	r.judge(brokenSource()...)
	r.judge(healthyAll()...)
	r.judge(brokenSource()...) // and is failing now
	r.step()
	is := r.onlyIssue()
	if is.Recurrence != 1 || is.State != alert.StateOpen {
		t.Errorf("one issue, open, as the health is now: %+v", is)
	}
	if got := r.pub.events(); len(got) != 1 {
		t.Errorf("only what is bad now is told: %v", got)
	}
	r.step()
	if len(r.pub.all()) != 1 {
		t.Error("the history is not replayed on the next step")
	}
}

// [REQ-184] the kinds of a rule are closed: the check that says what is wrong picks the kind, a rule of the definitions takes the place of the product's
// rule of the same id, and the rule an anomaly would need is not accepted yet.
func TestRuleKindsAndChoice(t *testing.T) {
	cases := []struct {
		check, state, rule string
	}{
		{observe.CheckRunFailed, "failing", "default-run-failed"},
		{observe.CheckGuardBlocked, "failing", "default-run-failed"},
		{observe.CheckStale, "degraded", "default-no-data"},
		{observe.CheckNoData, "degraded", "default-no-data"},
		{observe.CheckCaptureIncomplete, "degraded", "default-no-data"},
		{observe.CheckExpectation, "degraded", "default-expectation"},
		{observe.CheckObjectivePrefix + "ob.fresh", "degraded", "default-objective"},
		{observe.CheckUnbalanced, "degraded", "default-health"},
		{observe.CheckApplyHeld, "degraded", "default-health"},
	}
	rules := alert.Merge(alert.Builtin(), nil)
	for _, c := range cases {
		got, ok := alert.Choose(rules, cause("dataset", "src/ds", c.check, c.state))
		if !ok || got.ID != c.rule {
			t.Errorf("check %s: rule %q, want %q", c.check, got.ID, c.rule)
		}
	}
	over, ps := alert.ParseRule([]byte(`{"id":"default-no-data","kind":"no_data","severity":"critical","route":"oncall","match":{"resource_kind":"dataset"}}`))
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	merged := alert.Merge(alert.Builtin(), []alert.Rule{over})
	if got, _ := alert.Choose(merged, cause("dataset", "d", observe.CheckNoData, "degraded")); got.Severity != "critical" || got.Route != "oncall" || got.Origin != alert.OriginDefinition {
		t.Errorf("the rule of the definitions replaces the product's: %+v", got)
	}
	if got, _ := alert.Choose(merged, cause("source", "s", observe.CheckStale, "degraded")); got.ID != "default-health" {
		t.Errorf("a stale source is out of the narrowed rule and falls to the general one: %+v", got)
	}
	off, _ := alert.ParseRule([]byte(`{"id":"default-health","kind":"health_worsened","enabled":false}`))
	if _, ok := alert.Choose(alert.Merge(alert.Builtin(), []alert.Rule{off}), cause("dataset", "d", observe.CheckUnbalanced, "degraded")); ok {
		t.Error("a rule that is turned off matches nothing")
	}
	for _, body := range []string{
		`{"id":"x","kind":"anomaly"}`, `{"id":"x","kind":"threshold"}`, `{"id":"X","kind":"no_data"}`, `{"id":"x","kind":"no_data","severity":"fatal"}`,
		`{"id":"x","kind":"no_data","route":"Ada Lovelace"}`, `{"id":"x","kind":"no_data","min_state":"failing"}`, `{"id":"x","kind":"no_data","owner":"ada"}`,
		`{"id":"x","kind":"health_worsened","match":{"objective":"ob.a"}}`, `{"id":"x","kind":"run_failed","match":{"resource_id":"a"}}`,
	} {
		if _, ps := alert.ParseRule([]byte(body)); len(ps) == 0 {
			t.Errorf("%s: a rule that is not allowed was accepted", body)
		}
	}
}

// [REQ-184] a rule that names a route and a root cause picks the alerts of that root cause for that route, and a root cause no rule is about is no issue.
func TestRuleRouteAndNoRule(t *testing.T) {
	r := newRig(t, alert.NewMem())
	rule, ps := alert.ParseRule([]byte(`{"id":"inventory","kind":"run_failed","severity":"warning","route":"oncall","match":{"resource_kind":"source","resource_id":"src"}}`))
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	r.defs.list = []alert.Rule{rule}
	r.judge(brokenSource()...)
	r.step()
	if is := r.onlyIssue(); is.RuleID != "inventory" || is.Route != "oncall" || is.Severity != "warning" {
		t.Fatalf("the rule that names the source is chosen: %+v", is.Occurrence)
	}
	r.step()
	if got := r.send.messages(alert.EventOpened); len(got) != 1 || got[0].Route != "oncall" {
		t.Errorf("handed over to the route of the rule: %+v", got)
	}
	r2 := newRig(t, alert.NewMem())
	off, _ := alert.ParseRule([]byte(`{"id":"default-run-failed","kind":"run_failed","enabled":false}`))
	offHealth, _ := alert.ParseRule([]byte(`{"id":"default-health","kind":"health_worsened","enabled":false}`))
	r2.defs.list = []alert.Rule{off, offHealth}
	r2.judge(brokenSource()...)
	r2.step()
	if is := r2.issues(); len(is) != 0 || len(r2.pub.all()) != 0 {
		t.Errorf("no rule, no issue: %+v", is)
	}
}

// [REQ-184] an issue ends when its root cause is not bad, even when the resource is dropped from the definitions and no transition tells it; and a resource
// that is affected by a second cause stays under the first until that is over.
func TestIssueEndsWithItsRootCause(t *testing.T) {
	r := newRig(t, alert.NewMem())
	r.judge(brokenSource()...)
	r.step()
	r.judge() // the definitions are dropped: no row of the health is left, and no transition is made for it
	r.step()
	if is := r.onlyIssue(); is.State != alert.StateResolved {
		t.Errorf("a root cause that is not in the health any more ends its issue: %+v", is)
	}

	r = newRig(t, alert.NewMem())
	a, b := cause("source", "a", "run_failed", "failing"), cause("source", "b", "stale", "degraded")
	r.judge(bad("source", "a", "failing", "run_failed"), bad("source", "b", "degraded", "stale"), under("object_type", "T", a, b))
	r.step()
	if len(r.issues()) != 2 {
		t.Fatalf("a type under two roots is under two issues: %+v", r.issues())
	}
	r.judge(good("source", "a"), bad("source", "b", "degraded", "stale"), under("object_type", "T", b))
	r.step()
	byRoot := map[string]alert.Issue{}
	for _, is := range r.issues() {
		byRoot[is.RootID] = is
	}
	if byRoot["a"].State != alert.StateResolved || byRoot["b"].State != alert.StateOpen {
		t.Errorf("a is over and b goes on: %+v", byRoot)
	}
	if m, _ := r.st.Members(r.ctx, byRoot["b"].ID); len(m) != 2 {
		t.Errorf("the type stays under b: %+v", m)
	}
}

// [REQ-1241] a hand-over that fails is tried again after a wait, is kept as failed with a code and no more, and is dead after its tries or when the receiver
// refuses it; the key is the same every time, and a key that was made is not made twice.
func TestHandOverRetriesAndKeys(t *testing.T) {
	r := newRig(t, alert.NewMem())
	calls := 0
	r.send.fail = func(m alert.Message) *alert.SendError {
		calls++
		if calls < 3 {
			return &alert.SendError{Code: alert.CodeServer, Retryable: true}
		}
		return nil
	}
	r.judge(brokenSource()...)
	r.step()
	id := r.onlyIssue().ID
	d := mustDeliveries(t, r, id)[0]
	if d.State != alert.DeliveryFailed || d.Attempts != 1 || d.LastError != alert.CodeServer || !d.NextAt.After(r.clock.Now()) {
		t.Fatalf("the first try failed and waits: %+v", d)
	}
	r.step()
	if d = mustDeliveries(t, r, id)[0]; d.Attempts != 1 {
		t.Fatalf("it is not tried before its time: %+v", d)
	}
	r.clock.Advance(time.Minute)
	r.step()
	r.clock.Advance(5 * time.Minute)
	r.step()
	d = mustDeliveries(t, r, id)[0]
	if d.State != alert.DeliverySent || d.Attempts != 3 || d.SentAt == nil || d.LastError != "" {
		t.Fatalf("the third try goes through: %+v", d)
	}
	keys := map[string]bool{}
	for _, m := range r.send.messages(alert.EventOpened) {
		keys[m.Key] = true
	}
	if len(keys) != 1 || len(r.send.messages(alert.EventOpened)) != 3 {
		t.Errorf("three tries of one key: %v", keys)
	}
	r.clock.Advance(24 * time.Hour)
	r.step()
	if len(r.send.messages(alert.EventOpened)) != 3 {
		t.Error("what was sent is never sent again")
	}

	r2 := newRig(t, alert.NewMem())
	r2.send.fail = func(alert.Message) *alert.SendError { return &alert.SendError{Code: alert.CodeRefused} }
	r2.judge(brokenSource()...)
	r2.step()
	if d := mustDeliveries(t, r2, r2.onlyIssue().ID)[0]; d.State != alert.DeliveryDead || d.LastError != alert.CodeRefused || d.Attempts != 1 {
		t.Errorf("a refusal is not tried again: %+v", d)
	}

	r3 := newRig(t, alert.NewMem())
	r3.send.fail = func(alert.Message) *alert.SendError {
		return &alert.SendError{Code: alert.CodeConnect, Retryable: true}
	}
	r3.judge(brokenSource()...)
	for i := 0; i < alert.MaxAttempts+2; i++ {
		r3.step()
		r3.clock.Advance(7 * time.Hour)
	}
	if d := mustDeliveries(t, r3, r3.onlyIssue().ID)[0]; d.State != alert.DeliveryDead || d.Attempts != alert.MaxAttempts {
		t.Errorf("the tries are used up: %+v", d)
	}

	// the same alert made twice is one: the store keeps the first
	st := alert.NewMem()
	del := alert.Delivery{Key: "k", KG: kg, IssueID: "iss", Event: alert.EventOpened, Route: "default", State: alert.DeliveryPending, NextAt: epoch, CreatedAt: epoch, Body: []byte(`{}`)}
	for i := 0; i < 2; i++ {
		if err := st.Apply(r.ctx, alert.Change{Deliveries: []alert.Delivery{del}}); err != nil {
			t.Fatal(err)
		}
	}
	if all, _ := st.Deliveries(r.ctx, ""); len(all) != 1 {
		t.Errorf("a key is made once: %d", len(all))
	}
}

// [REQ-1241] what goes out holds ids, codes and times and the way to read the alert, and no free text.
func TestMessageHoldsNoValues(t *testing.T) {
	r := newRig(t, alert.NewMem())
	r.judge(brokenSource()...)
	r.step()
	m := r.send.messages(alert.EventOpened)[0]
	for _, want := range []string{`"type":"issue_opened"`, `"recurrence":1`, `"issue_id":"` + r.onlyIssue().ID + `"`, `"resource_id":"src"`, `"check":"run_failed"`, `"read_at":"/v1/alerts/`} {
		if !contains(string(m.Body), want) {
			t.Errorf("the message lacks %s: %s", want, m.Body)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
