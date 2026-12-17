package httpapi_test

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// irReviewFake is the fake service with the review of a run: a run that waits is confirmed into computing and discarded into discarded.
type irReviewFake struct {
	*irFake
	applies  []string
	confirms []int64
	discards []int64
	busy     bool
}

func (f *irReviewFake) StartApply(ctx context.Context, kg, source string, accept []string, mode string) (ingestsvc.RunID, error) {
	no, err := f.Start(ctx, kg, source, accept)
	if err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applies = append(f.applies, mode)
	r := f.runs[no]
	r.ApplyMode, r.Stage = mode, "awaiting_confirmation"
	f.runs[no] = r
	return no, nil
}

func (f *irReviewFake) Confirm(_ context.Context, no ingestsvc.RunID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirms = append(f.confirms, no)
	if f.busy {
		return kernel.Errorf(ingestsvc.CodeKGGateTaken, "busy")
	}
	r := f.runs[no]
	r.Stage = "computing"
	f.runs[no] = r
	return nil
}

func (f *irReviewFake) Discard(_ context.Context, no ingestsvc.RunID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.discards = append(f.discards, no)
	r := f.runs[no]
	r.Stage, r.EndedAt = "discarded", irStart
	f.runs[no] = r
	return nil
}

// [REQ-492] [REQ-416]
// A start with apply after_review waits for its review and offers the confirm and the discard; the confirm and the discard answer 202 with
// the run, write one audit line each, are refused for a run that does not wait (conflict.state_not_allowed), and a KG that another run holds
// is the same refusal with the reason kg_busy. A caller who may not run sources is refused; a service that cannot review answers that the
// server takes no part, and a start that says nothing of how it is applied goes on as before.
func TestRvwRoutesConfirmAndDiscardARunThatWaits(t *testing.T) {
	fake := &irReviewFake{irFake: irNewFake()}
	fake.irPut(irRun(7, "src_inventory", "succeeded"))
	e := irServer(t, fake, access.RoleOperator)
	r := e.irPost("/v1/sync-runs", `{"kg":"main","source_id":"src_inventory","apply":"after_review"}`, "key-rvw-0001")
	e.irFits("POST", "/v1/sync-runs", r)
	data := irData(t, r)
	if r.status != http.StatusAccepted || data["stage"] != "awaiting_confirmation" || data["apply_mode"] != "after_review" || len(fake.applies) != 1 || fake.applies[0] != "after_confirmation" {
		t.Fatalf("a start after the review: %d %s %v", r.status, r.body, fake.applies)
	}
	actions := r.json(t)["meta"].(map[string]any)["allowed_actions"].([]any)
	if len(actions) != 4 || actions[2].(map[string]any)["action"] != "confirm" || actions[2].(map[string]any)["allowed"] != true || actions[3].(map[string]any)["action"] != "discard" {
		t.Errorf("the actions of a run that waits: %v", actions)
	}
	r = e.irPost("/v1/sync-runs", `{"kg":"main","source_id":"src_inventory","apply":"sometimes"}`, "key-rvw-0002")
	if r.status != http.StatusUnprocessableEntity {
		t.Errorf("a start that names a way to apply that is not one: %d %s", r.status, r.body)
	}
	r = e.irPost("/v1/sync-runs/R-000008:confirm", "", "key-rvw-0003")
	e.irFits("POST", "/v1/sync-runs/{run_id}:confirm", r)
	if r.status != http.StatusAccepted || irData(t, r)["stage"] != "computing" || len(fake.confirms) != 1 {
		t.Fatalf("a confirm: %d %s", r.status, r.body)
	}
	r = e.irPost("/v1/sync-runs/R-000008:confirm", "", "key-rvw-0004")
	if r.status != http.StatusConflict || len(fake.confirms) != 1 {
		t.Errorf("a confirm of a run that does not wait: %d %s", r.status, r.body)
	}
	r = e.irPost("/v1/sync-runs/R-000007:discard", "", "key-rvw-0005")
	if r.status != http.StatusConflict || len(fake.discards) != 0 {
		t.Errorf("a discard of a run that is over: %d %s", r.status, r.body)
	}
	second := e.irPost("/v1/sync-runs", `{"kg":"main","source_id":"src_inventory","apply":"after_review"}`, "key-rvw-0006")
	no := irData(t, second)["id"].(string)
	fake.busy = true
	r = e.irPost("/v1/sync-runs/R-000009:confirm", "", "key-rvw-0007")
	if r.status != http.StatusConflict || irParams(t, r)["reason"] != "kg_busy" {
		t.Errorf("a confirm while the KG is busy: %d %s", r.status, r.body)
	}
	r = e.irPost("/v1/sync-runs/R-000009:discard", "", "key-rvw-0008")
	e.irFits("POST", "/v1/sync-runs/{run_id}:discard", r)
	if r.status != http.StatusAccepted || irData(t, r)["stage"] != "discarded" || no != "R-000009" || len(fake.discards) != 1 {
		t.Errorf("a discard: %d %s", r.status, r.body)
	}
	var events []any
	for _, l := range e.irAudits() {
		events = append(events, l["event"])
	}
	if want := []any{"sync_run_started", "sync_run_confirmed", "sync_run_started", "sync_run_discarded"}; !slices.Equal(events, want) {
		t.Errorf("the audit lines: %v", events)
	}
	viewer := irServer(t, fake, access.RoleViewer)
	if r = viewer.irPost("/v1/sync-runs/R-000009:confirm", "", "key-rvw-0009"); r.status != http.StatusForbidden {
		t.Errorf("a confirm by a viewer: %d %s", r.status, r.body)
	}
	for _, verb := range []string{"confirm", "discard"} {
		none := irServer(t, nil, access.RoleOperator)
		if r = none.irPost("/v1/sync-runs/R-000007:"+verb, "", "key-rvw-0020"); r.status != http.StatusServiceUnavailable || r.code(t) != "server.feature_disabled" {
			t.Errorf("a %s on a server without the service: %d %s", verb, r.status, r.body)
		}
	}
	plain := irNewFake()
	plain.irPut(irRun(7, "src_inventory", "awaiting_confirmation"))
	p := irServer(t, plain, access.RoleOperator)
	if r = p.irPost("/v1/sync-runs/R-000007:confirm", "", "key-rvw-0010"); r.status != http.StatusServiceUnavailable {
		t.Errorf("a confirm on a service that cannot review: %d %s", r.status, r.body)
	}
	if r = p.irPost("/v1/sync-runs", irStartBody, "key-rvw-0011"); r.status != http.StatusAccepted {
		t.Errorf("a start that says nothing of how it is applied: %d %s", r.status, r.body)
	}
}

// [REQ-121] [REQ-124]
// A source that has a schedule says it in its view (how often, how the run is applied, when the next run is due, whether the schedule is
// paused), as the contract declares; a source with none has no such field.
func TestRvwASourceViewSaysItsSchedule(t *testing.T) {
	fake := irNewFake()
	fake.sources = irSources()
	fake.sources[0].Schedule = &ingestsvc.SourceSchedule{Every: 90 * time.Minute, Apply: "after_review", NextAt: irStart.Add(time.Hour)}
	e := irServer(t, fake, access.RoleOperator)
	r := e.get("/v1/sources/src_inventory")
	e.irFits("GET", "/v1/sources/{source_id}", r)
	sc, _ := irData(t, r)["schedule"].(map[string]any)
	if sc["every_seconds"] != 5400.0 || sc["apply"] != "after_review" || sc["paused"] != false || sc["next_at"] != "2030-01-02T04:04:05Z" {
		t.Errorf("the schedule of a source: %v", sc)
	}
	r = e.get("/v1/sources/src_billing")
	e.irFits("GET", "/v1/sources/{source_id}", r)
	if _, has := irData(t, r)["schedule"]; has {
		t.Errorf("a source with no schedule has one: %s", r.body)
	}
}

// [REQ-185]
// The timeline of a source has an event for each of its runs, newest first, with the kind its stage and end say, the run it is made from
// and a sentence of counts; it goes on by a cursor; a resource kind that is not one, and a source that has no run and no definition, are
// not found.
func TestRvwTheTimelineOfASourceHasAnEventForEachRun(t *testing.T) {
	fake := irNewFake()
	fake.sources = irSources()
	fake.irPut(irRun(7, "src_inventory", "succeeded"))
	stopped := irRun(8, "src_inventory", "canceled")
	stopped.End = ingestsvc.End{Code: "ingest_guard_stop"}
	fake.irPut(stopped)
	fake.irPut(irRun(9, "src_inventory", "awaiting_confirmation"))
	fake.irPut(irRun(10, "src_other", "succeeded"))
	e := irServer(t, fake, access.RoleViewer)
	r := e.get("/v1/resources/source/src_inventory/timeline")
	e.irFits("GET", "/v1/resources/{resource_kind}/{resource_id}/timeline", r)
	events, _ := r.json(t)["data"].([]any)
	if r.status != http.StatusOK || len(events) != 3 {
		t.Fatalf("the timeline: %d %s", r.status, r.body)
	}
	kinds := []string{}
	for _, ev := range events {
		kinds = append(kinds, ev.(map[string]any)["event_kind"].(string))
	}
	if !slices.Equal(kinds, []string{"sync_waiting_confirmation", "guard_blocked", "sync_succeeded"}) {
		t.Errorf("the kinds of the events: %v", kinds)
	}
	if first := events[0].(map[string]any); first["ref"].(map[string]any)["id"] != "R-000009" || first["severity"] != "warning" || first["resource_id"] != "src_inventory" {
		t.Errorf("the newest event: %v", first)
	}
	r = e.get("/v1/resources/source/src_inventory/timeline?limit=2")
	e.irFits("GET", "/v1/resources/{resource_kind}/{resource_id}/timeline", r)
	next, _ := r.json(t)["meta"].(map[string]any)["result_complete"].(map[string]any)["next_cursor"].(string)
	if next == "" || len(r.json(t)["data"].([]any)) != 2 {
		t.Fatalf("a page of two: %s", r.body)
	}
	r = e.get("/v1/resources/source/src_inventory/timeline?limit=2&cursor=" + next)
	if rest, _ := r.json(t)["data"].([]any); r.status != http.StatusOK || len(rest) != 1 {
		t.Errorf("the page after the cursor: %d %s", r.status, r.body)
	}
	if r = e.get("/v1/resources/object/x/timeline"); r.status != http.StatusNotFound {
		t.Errorf("a resource kind that is not one: %d %s", r.status, r.body)
	}
	if r = e.get("/v1/resources/source/src_none/timeline"); r.status != http.StatusNotFound {
		t.Errorf("a source that has no run and no definition: %d %s", r.status, r.body)
	}
}
