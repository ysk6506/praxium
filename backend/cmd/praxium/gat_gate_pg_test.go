package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// The runs of one KG and its gate over REST, on PostgreSQL and a real server (ADR-0260). Two or more sources write the one KG; each is defined after the runs of the ones
// before it began, so the runs keep definition sets of their own. Every helper they add starts with gat.

// gatSource defines a source of the cases kind of the name given, with a file of its own, so that it writes objects other sources do not.
func gatSource(t *testing.T, s *irwServer, key string) {
	t.Helper()
	r := strings.NewReplacer("src_cases", key, "ds_cases", "ds_"+key, "cases.csv", key+".csv", "f_cases", "f_"+key, "PC-", strings.ToUpper(key)+"-")
	rstDefine(t, s, key, r.Replace(rstCasesSource), impMapping(key, r.Replace(rstCasesFeed)), key+".csv", "ds_"+key, r.Replace(rstCasesCSV))
}

// gatStart starts a run of the source and gives its id.
func gatStart(t *testing.T, s *irwServer, key string) string {
	t.Helper()
	run := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "gat-start-"+key, `{"kg":"main","source_id":"`+key+`","accept":["first_apply"]}`)
	rstOK(t, "run "+key, run, http.StatusAccepted)
	return irwRunID(t, run)
}

// gatStage waits until the run is in one of the stages and gives its answer.
func gatStage(t *testing.T, s *irwServer, id string, stages ...string) irwAnswer {
	t.Helper()
	return rstPoll(t, s, "/v1/sync-runs/"+id, stages, "data", "stage")
}

// gatConfirmToEnd confirms a run that waits for its review and waits for its end.
func gatConfirmToEnd(t *testing.T, s *irwServer, id string) {
	t.Helper()
	rstOK(t, "confirm "+id, rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+id+":confirm", "gat-confirm-"+id, `{}`), http.StatusAccepted)
	if end := gatStage(t, s, id, "succeeded", "failed", "canceled", "discarded"); irwAt(end.doc, "data", "stage") != "succeeded" || irwAt(end.doc, "data", "waiting_for") != nil {
		t.Fatalf("the run %s that was confirmed: %s", id, end.text)
	}
}

// [REQ-1960] [REQ-1964] [REQ-1965]
// The reproduction of the report: two sources write one KG, defined one after the other, and both runs wait for their review. The second does not wait behind the first (a
// run that waits for a person is no part of the line at the gate), a person confirms the first and it is applied (it is not left applying), a third run goes on to its review
// meanwhile, and the others are confirmed in turn, the newest first: every run ends as succeeded and the KG holds the objects of all three.
func TestGatRunsThatWaitForAPersonLetEachOtherAndTheRunsAfterThemGoOn(t *testing.T) {
	s := rstServe(t)
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "gat-kg-make", `{"name":"main","role":"production"}`), http.StatusCreated)
	gatSource(t, s, "src_one")
	first := gatStart(t, s, "src_one")
	gatStage(t, s, first, "awaiting_confirmation")
	gatSource(t, s, "src_two") // a new definition set: the next run keeps a newer set than the first
	second := gatStart(t, s, "src_two")
	if a := gatStage(t, s, second, "awaiting_confirmation"); irwAt(a.doc, "data", "waiting_for") != nil {
		t.Fatalf("the run that waits for its review while another does: %s", a.text)
	}
	gatConfirmToEnd(t, s, first)
	gatSource(t, s, "src_three")
	third := gatStart(t, s, "src_three")
	gatStage(t, s, third, "awaiting_confirmation")
	gatConfirmToEnd(t, s, third)
	gatConfirmToEnd(t, s, second)
	found := rstDo(t, s, http.MethodPost, "/v1/kgs/main/objects:search", "", `{"object_type":"InvestmentCase","shape":"items"}`)
	if rows, _ := irwAt(found.doc, "data").([]any); len(rows) != 9 {
		t.Errorf("the KG holds %d cases of the three sources, not 9: %s", len(rows), found.text)
	}
	s.irwNone(t)
}

// gatHold makes the write of the first chunk of an apply wait until release is closed, and tells with held that it has begun.
func gatHold(faults *applyFaults) (held, release chan struct{}) {
	held, release = make(chan struct{}), make(chan struct{})
	var once sync.Once
	faults.setChunk(func(ctx context.Context) error {
		once.Do(func() {
			close(held)
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
		return nil
	})
	return held, release
}

// [REQ-1961] [REQ-1962] [REQ-1965]
// While a run of the KG is at work, the run that waits for its review says which run it waits for (waiting_for, with the id), its confirm is not offered in allowed_actions and
// is refused with that run and what to do about it; its discard is offered and works. A run that has read its source and waits for the gate says it too. When the run at work
// ends, the run at the gate goes on and ends as succeeded, and the run that waited for its review is confirmed.
func TestGatARunThatWaitsForAnotherRunSaysWhichAndItsConfirmIsRefusedWithIt(t *testing.T) {
	faults := &applyFaults{}
	s, _ := rstServeTuned(t, "-solo-approval", func(w *wiring) {
		w.wrapKGs = func(k ingestsvc.KGs) ingestsvc.KGs { return faultedKGs{KGs: k, f: faults} }
	})
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "gat-kg-make", `{"name":"main","role":"production"}`), http.StatusCreated)
	for _, key := range []string{"src_one", "src_two", "src_three", "src_four"} {
		gatSource(t, s, key)
	}
	one, two, four := gatStart(t, s, "src_one"), gatStart(t, s, "src_two"), gatStart(t, s, "src_four")
	for _, id := range []string{one, two, four} {
		gatStage(t, s, id, "awaiting_confirmation")
	}
	held, release := gatHold(faults)
	rstOK(t, "confirm "+one, rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+one+":confirm", "gat-confirm-one", `{}`), http.StatusAccepted)
	select {
	case <-held:
	case <-time.After(60 * time.Second):
		t.Fatalf("the run did not reach its apply: %s", s.errs())
	}
	// the run at work holds the gate: the run that waits for its review says so, offers no confirm and refuses it with the run and the way out
	waiting := rstDo(t, s, http.MethodGet, "/v1/sync-runs/"+two, "")
	if irwAt(waiting.doc, "data", "waiting_for", "run_id") != one || irwAt(waiting.doc, "data", "waiting_for", "reason") != "kg_busy" || irwAt(waiting.doc, "data", "waiting_for", "message") == "" {
		t.Errorf("the run that waits for its review, while %s is at work: %s", one, waiting.text)
	}
	if acts := rstActions(waiting.doc); acts["confirm"] || !acts["discard"] {
		t.Errorf("the actions of a run whose confirm is refused: %v", acts)
	}
	refused := rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+two+":confirm", "gat-confirm-two", `{}`)
	if refused.status != http.StatusConflict || irwAt(refused.doc, "code") != "conflict.state_not_allowed" || irwAt(refused.doc, "params", "run_id") != one || irwAt(refused.doc, "params", "reason") != "kg_busy" ||
		!strings.Contains(refused.text, one+":cancel") {
		t.Errorf("the confirm while another run is at work: %d %s", refused.status, refused.text)
	}
	// a run started now reads its source, then waits for the gate and says whom for
	third := gatStart(t, s, "src_three")
	var at irwAnswer
	for i := 0; i < 60; i++ {
		if at = rstDo(t, s, http.MethodGet, "/v1/sync-runs/"+third, ""); irwAt(at.doc, "data", "waiting_for", "run_id") == one {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if irwAt(at.doc, "data", "stage") != "receiving" || irwAt(at.doc, "data", "waiting_for", "run_id") != one {
		t.Errorf("the run that waits at the gate: %s", at.text)
	}
	// the discard of the run that waits for its review is not held back
	rstOK(t, "discard "+two, rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+two+":discard", "gat-discard-two", `{}`), http.StatusAccepted)
	close(release)
	if end := gatStage(t, s, one, "succeeded", "failed", "canceled", "discarded"); irwAt(end.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the run that was at work: %s", end.text)
	}
	gatStage(t, s, third, "awaiting_confirmation")
	gatConfirmToEnd(t, s, third)
	gatConfirmToEnd(t, s, four)
	s.irwNone(t)
}
