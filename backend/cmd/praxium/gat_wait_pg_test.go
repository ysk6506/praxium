package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// [REQ-1969]
// What a run that waits for a person says it waits for, and what its confirm is refused for, are one judgement: for each reason the run gives (the gate is held by a run at work, a
// run of older definitions is not over) the read of the run names the same run and reason as the refusal of its confirm, and offers no confirm; once the way is free the read says
// null and the confirm is taken. The run of older definitions that is slow to read its source is made by putting a run that waits for its review back to receiving, as the record
// of a run that is still reading its source is.
func TestGatWhatARunWaitsForAndWhatItsConfirmIsRefusedForAreOneJudgement(t *testing.T) {
	faults := &applyFaults{}
	s, dsn := rstServeTuned(t, "-solo-approval", func(w *wiring) {
		w.wrapKGs = func(k ingestsvc.KGs) ingestsvc.KGs { return faultedKGs{KGs: k, f: faults} }
	})
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "gat-kg-make", `{"name":"main","role":"production"}`), http.StatusCreated)
	for _, key := range []string{"src_one", "src_two", "src_three", "src_four"} {
		gatSource(t, s, key)
	}
	agree := func(t *testing.T, waiter, blocker, reason string) {
		t.Helper()
		read := rstDo(t, s, http.MethodGet, "/v1/sync-runs/"+waiter, "")
		list := rstDo(t, s, http.MethodGet, "/v1/sync-runs", "")
		refused := rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+waiter+":confirm", "gat-agree-"+reason, `{}`)
		if irwAt(read.doc, "data", "waiting_for", "run_id") != blocker || irwAt(read.doc, "data", "waiting_for", "reason") != reason || rstActions(read.doc)["confirm"] {
			t.Errorf("%s: the read of the run: %s", reason, read.text)
		}
		if refused.status != http.StatusConflict || irwAt(refused.doc, "params", "run_id") != blocker || irwAt(refused.doc, "params", "reason") != reason {
			t.Errorf("%s: the confirm of the run: %d %s", reason, refused.status, refused.text)
		}
		rows, _ := irwAt(list.doc, "data").([]any)
		listed := false
		for _, row := range rows {
			m, _ := row.(map[string]any)
			if m["id"] == waiter || m["run_id"] == waiter {
				w, _ := m["waiting_for"].(map[string]any)
				listed = w["run_id"] == blocker && w["reason"] == reason
			}
		}
		if !listed {
			t.Errorf("%s: the list of the runs does not say it: %s", reason, list.text)
		}
	}
	one, two, three, four := gatStart(t, s, "src_one"), gatStart(t, s, "src_two"), gatStart(t, s, "src_three"), gatStart(t, s, "src_four")
	for _, id := range []string{one, two, three, four} {
		gatStage(t, s, id, "awaiting_confirmation")
	}
	// the gate is held by a run at work
	held, release := gatHold(faults)
	rstOK(t, "confirm "+one, rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+one+":confirm", "gat-confirm-one", `{}`), http.StatusAccepted)
	select {
	case <-held:
	case <-time.After(60 * time.Second):
		t.Fatalf("the run did not reach its apply: %s", s.errs())
	}
	agree(t, two, one, "kg_busy")
	close(release)
	if end := gatStage(t, s, one, "succeeded", "failed", "canceled", "discarded"); irwAt(end.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the run that was at work: %s", end.text)
	}
	// a run of older definitions is not over: it keeps no set that the confirm would take
	gatSource(t, s, "src_five") // a new definition set
	rstSQL(t, dsn, fmt.Sprintf(`UPDATE sync_run SET stage = 'receiving' WHERE run_no = %s`, number(three)))
	agree(t, four, three, "older_definitions")
	rstSQL(t, dsn, fmt.Sprintf(`UPDATE sync_run SET stage = 'awaiting_confirmation' WHERE run_no = %s`, number(three)))
	if free := rstDo(t, s, http.MethodGet, "/v1/sync-runs/"+four, ""); irwAt(free.doc, "data", "waiting_for") != nil || !rstActions(free.doc)["confirm"] {
		t.Errorf("the run once the way is free: %s", free.text)
	}
	gatConfirmToEnd(t, s, four)
	gatConfirmToEnd(t, s, two)
	gatConfirmToEnd(t, s, three)
	s.irwNone(t)
}

// number is the number of a run id (R-000012).
func number(id string) string { return strings.TrimLeft(strings.TrimPrefix(id, "R-"), "0") }
