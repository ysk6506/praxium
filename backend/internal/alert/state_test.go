package alert_test

import (
	"errors"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// [REQ-1242] a heartbeat goes to every route on its interval with the status of the way alerts go; a way that has not worked through for three intervals, or
// whose store failed, says it is degraded with the reason; a route that failed is kept with the code, and the next beat that goes through clears it.
func TestHeartbeat(t *testing.T) {
	r := newRig(t, alert.NewMem())
	r.judge(healthyAll()...)
	r.step()
	r.svc.Beat(r.ctx)
	beats := r.send.messages(alert.EventHeartbeat)
	if len(beats) != 2 || beats[0].Route != "default" || beats[1].Route != "oncall" {
		t.Fatalf("a beat to each route: %+v", beats)
	}
	if !contains(string(beats[0].Body), `"status":"ok"`) || !contains(string(beats[0].Body), `"interval_seconds":60`) {
		t.Errorf("the beat says it is well and how often it comes: %s", beats[0].Body)
	}
	h, err := r.svc.Heartbeat(r.ctx)
	if err != nil || h.Status != alert.BeatOK || h.WorkedAt == nil || len(h.Routes) != 2 || h.Routes[0].Late || h.Routes[0].LastOKAt == nil {
		t.Fatalf("the status after a beat: %+v %v", h, err)
	}

	r.clock.Advance(5 * time.Minute) // the work has not gone through for more than three intervals
	r.svc.Beat(r.ctx)
	last := r.send.messages(alert.EventHeartbeat)
	if m := last[len(last)-1]; !contains(string(m.Body), `"status":"degraded"`) || !contains(string(m.Body), `"reason":"engine_stalled"`) {
		t.Errorf("a stalled way says so: %s", m.Body)
	}
	if h, _ = r.svc.Heartbeat(r.ctx); h.Status != alert.BeatDegraded || h.Reason != alert.ReasonEngineStalled || h.Routes[0].Late {
		t.Errorf("the status says it too, and the route that was just told is not late: %+v", h)
	}
	r.clock.Advance(3 * time.Minute)
	if h, _ = r.svc.Heartbeat(r.ctx); !h.Routes[0].Late {
		t.Errorf("a route that was not told for two intervals is late: %+v", h.Routes[0])
	}

	f := &failing{Store: alert.NewMem(), down: true}
	r2 := newRig(t, f)
	r2.judge(brokenSource()...)
	if _, err := r2.svc.Step(r2.ctx); err == nil {
		t.Fatal("the step fails")
	}
	r2.svc.Beat(r2.ctx)
	last = r2.send.messages(alert.EventHeartbeat)
	if m := last[len(last)-1]; !contains(string(m.Body), `"reason":"store_unavailable"`) {
		t.Errorf("a store that failed is said in the beat: %s", m.Body)
	}

	r3 := newRig(t, alert.NewMem())
	r3.send.fail = func(m alert.Message) *alert.SendError {
		if m.Route == "oncall" {
			return &alert.SendError{Code: alert.CodeConnect}
		}
		return nil
	}
	r3.step()
	r3.svc.Beat(r3.ctx)
	h, _ = r3.svc.Heartbeat(r3.ctx)
	if h.Routes[1].LastError != alert.CodeConnect || h.Routes[1].Failures != 1 || h.Routes[1].LastOKAt != nil || h.Routes[0].LastError != "" {
		t.Errorf("the failed route keeps the code: %+v", h.Routes)
	}
	r3.send.fail = nil
	r3.clock.Advance(time.Minute)
	r3.svc.Beat(r3.ctx)
	if h, _ = r3.svc.Heartbeat(r3.ctx); h.Routes[1].LastError != "" || h.Routes[1].Failures != 0 || h.Routes[1].LastOKAt == nil {
		t.Errorf("a beat that goes through clears it: %+v", h.Routes[1])
	}
	if a, b := r3.send.messages(alert.EventHeartbeat)[0].Key, r3.send.messages(alert.EventHeartbeat)[2].Key; a == b {
		t.Errorf("a beat of another slot has another key")
	}
}

// [REQ-1243] an operator acknowledges the open occurrence once (a second time changes nothing and keeps who took it), a resolved issue cannot be taken, and a
// silence holds the hand-over back while it lasts: the issue is opened, the stream is told, the hand-over is kept as silenced and never sent, and after the
// silence ends the next alert goes out.
func TestAcknowledgeAndSilence(t *testing.T) {
	r := newRig(t, alert.NewMem())
	r.judge(brokenSource()...)
	r.step()
	id := r.onlyIssue().ID
	all := alert.WholeSight{}
	occ, changed, found, err := r.svc.Acknowledge(r.ctx, id, "ada", all)
	if err != nil || !found || !changed || occ.AckedBy != "ada" || occ.AckedAt == nil {
		t.Fatalf("taken: %+v %v %v %v", occ, changed, found, err)
	}
	r.clock.Advance(time.Minute)
	if occ, changed, _, _ = r.svc.Acknowledge(r.ctx, id, "grace", all); changed || occ.AckedBy != "ada" {
		t.Errorf("a second ack changes nothing: %+v %v", occ, changed)
	}
	if _, _, found, _ = r.svc.Acknowledge(r.ctx, "iss_nothing", "ada", all); found {
		t.Error("an issue that is not there is not found")
	}

	until := r.clock.Now().Add(2 * time.Hour)
	sl, found, err := r.svc.SetSilence(r.ctx, id, "ada", until, "planned work", all)
	if err != nil || !found || sl.ID == 0 {
		t.Fatalf("silenced: %+v %v %v", sl, found, err)
	}
	if _, _, err := r.svc.SetSilence(r.ctx, id, "ada", r.clock.Now().Add(time.Second), "", all); err == nil {
		t.Error("a silence of seconds is refused")
	}
	if _, _, err := r.svc.SetSilence(r.ctx, id, "ada", r.clock.Now().Add(31*24*time.Hour), "", all); err == nil {
		t.Error("a silence of more than 30 days is refused")
	}
	r.judge(healthyAll()...)
	r.step()
	if m := r.send.messages(alert.EventResolved); len(m) != 0 {
		t.Errorf("a silenced issue is not handed over: %+v", m)
	}
	var silenced int
	for _, d := range mustDeliveries(t, r, id) {
		if d.Event == alert.EventResolved && d.State == alert.DeliverySilenced {
			silenced++
		}
	}
	if silenced != 1 {
		t.Error("the hand-over of the resolution is kept as silenced")
	}
	if got := r.pub.all(); got[len(got)-1].Event != alert.EventResolved || got[len(got)-1].Delivery != "silenced" {
		t.Errorf("the stream still tells it, and says it is silenced: %+v", got[len(got)-1])
	}
	if _, _, _, err := r.svc.Acknowledge(r.ctx, id, "ada", all); !alert.IsNotOpen(err) {
		t.Errorf("a resolved issue cannot be taken: %v", err)
	}

	ended, found, err := r.svc.EndSilence(r.ctx, id, "ada", all)
	if err != nil || !found || !ended {
		t.Fatalf("ended: %v %v %v", ended, found, err)
	}
	if ended, _, _ = r.svc.EndSilence(r.ctx, id, "ada", all); ended {
		t.Error("nothing is left to end")
	}
	r.judge(brokenSource()...)
	r.step()
	if got := r.pub.all(); got[len(got)-1].Event != alert.EventRecurred || got[len(got)-1].Delivery != "webhook" {
		t.Errorf("after the silence the recurrence is handed over: %+v", got[len(got)-1])
	}
	if m := r.send.messages(alert.EventRecurred); len(m) != 1 {
		t.Errorf("one hand-over of the recurrence: %+v", m)
	}
	d, found, _ := r.svc.Get(r.ctx, id, all)
	if !found || len(d.Silences) != 1 || d.Silences[0].EndedAt == nil || len(d.Occurrences) != 2 {
		t.Errorf("the silence is kept in the history: %+v", d.Silences)
	}
}

// [REQ-1243] a caller sees an issue only when it sees the root cause: an issue of a root cause it does not read is not in the list, not found by its id,
// and cannot be taken or silenced; what is under an issue is shown only as far as it sees; the number hidden is told only to a caller that may be told; and
// a caller that is cut by rows is not told a check that is made of rows.
func TestAlertsAreSeenByTheScope(t *testing.T) {
	r := newRig(t, alert.NewMem())
	rowsC := cause("dataset", "src/ds", observe.CheckExpectation, "degraded")
	r.judge(bad("source", "src", "failing", "run_failed"), under("object_type", "Server", cause("source", "src", "run_failed", "failing")),
		bad("dataset", "src/ds", "degraded", observe.CheckExpectation), under("object_type", "Rack", rowsC))
	r.step()
	if len(r.issues()) != 2 {
		t.Fatalf("two root causes: %+v", r.issues())
	}
	srcID, dsID := alert.IssueID(kg, "source", "src"), alert.IssueID(kg, "dataset", "src/ds")

	whole, err := r.svc.Issues(r.ctx, kg, alert.WholeSight{})
	if err != nil || len(whole.Views) != 2 || whole.SomeHidden || whole.Hidden == nil || *whole.Hidden != 0 {
		t.Fatalf("a caller that sees all: %+v %v", whole, err)
	}

	onlyRack := sight{sees: func(kind, id string) bool { return kind == "object_type" && id == "Rack" || kind == "dataset" }}
	list, _ := r.svc.Issues(r.ctx, kg, onlyRack)
	if len(list.Views) != 1 || list.Views[0].Issue.ID != dsID || !list.SomeHidden || list.Hidden != nil {
		t.Fatalf("only the issue whose root is seen, and the count of the hidden not told: %+v", list)
	}
	if v := list.Views[0]; len(v.Members) != 2 {
		t.Errorf("the dataset and the type under it are seen: %+v", v.Members)
	}
	exact := onlyRack
	exact.exact = true
	if list, _ = r.svc.Issues(r.ctx, kg, exact); list.Hidden == nil || *list.Hidden != 1 {
		t.Errorf("a caller that may be told is told how many: %+v", list.Hidden)
	}
	if _, found, _ := r.svc.Get(r.ctx, srcID, onlyRack); found {
		t.Error("an issue whose root is not seen is not found")
	}
	if _, _, found, err := r.svc.Acknowledge(r.ctx, srcID, "ada", onlyRack); found || err != nil {
		t.Errorf("and cannot be taken: %v %v", found, err)
	}
	if _, found, _ := r.svc.SetSilence(r.ctx, srcID, "ada", r.clock.Now().Add(time.Hour), "", onlyRack); found {
		t.Error("and cannot be silenced")
	}
	if _, found, _ := r.svc.EndSilence(r.ctx, srcID, "ada", onlyRack); found {
		t.Error("nor its silence ended")
	}
	if is, _, _ := r.svc.Find(r.ctx, srcID); is.ID != srcID {
		t.Error("Find judges nothing: the caller asks the scope of the KG first")
	}

	onlySrc := sight{sees: func(kind, id string) bool { return kind == "source" || kind == "object_type" && id == "Server" }}
	if d, found, _ := r.svc.Get(r.ctx, srcID, onlySrc); !found || len(d.Members) != 2 || d.Check != "run_failed" {
		t.Errorf("seen: %+v", d)
	}
	cut := sight{rowCut: true}
	if d, found, _ := r.svc.Get(r.ctx, dsID, cut); !found || d.Check != "" {
		t.Errorf("a check of rows is not told to a caller cut by rows: %+v", d.Check)
	}
	if d, _, _ := r.svc.Get(r.ctx, srcID, cut); d.Check != "run_failed" {
		t.Errorf("a check of how a run ended is: %+v", d.Check)
	}
}

// [REQ-1243] the kinds of a store error stay errors of the store: an ack of an issue that is not open is ErrNotOpen.
func TestNotOpenIsTheSentinel(t *testing.T) {
	if !alert.IsNotOpen(alert.ErrNotOpen) || alert.IsNotOpen(errors.New("x")) {
		t.Error("IsNotOpen tells the sentinel")
	}
}
