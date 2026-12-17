package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What keeps a run out of a KG, and what a run does when its apply breaks, over REST (ADR-0254 decisions 2, 3 and 6): a KG that is being moved to the hash key, or whose move
// was stopped halfway, takes no run and says why and what to do; a run whose apply breaks ends, and a run that is canceled ends. Every helper starts with rst.

// rstRefusal checks a refusal of a start: 409, the reason in params, and a sentence and a fix that name what to do.
func rstRefusal(t *testing.T, what string, a irwAnswer, reason string, words ...string) {
	t.Helper()
	if a.status != http.StatusConflict || irwAt(a.doc, "code") != "conflict.state_not_allowed" || irwAt(a.doc, "params", "reason") != reason {
		t.Fatalf("%s: %d %s, wanted a 409 with the reason %s", what, a.status, a.text, reason)
	}
	for _, w := range words {
		if !strings.Contains(a.text, w) {
			t.Errorf("%s: the answer does not say %q: %s", what, w, a.text)
		}
	}
	if irwAt(a.doc, "fix") == nil || irwAt(a.doc, "detail") == nil {
		t.Errorf("%s: the answer has no sentence or no fix: %s", what, a.text)
	}
}

// [REQ-1893]
// A move of a KG to the hash key that goes on takes no run (rekey_running), and one that was stopped halfway takes none either (graph_apply_in_progress) until the move is
// finished: each refusal says why and what to do, the actions of the KG say the same, and once the move has succeeded the same run is taken.
func TestRstARunOnAKGWhoseMoveGoesOnOrWasStoppedIsRefusedWithTheWayOut(t *testing.T) {
	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	s, dsn := rstServeTuned(t, "-solo-approval", func(w *wiring) {
		w.rekeyTune = rekeyTune{chunkRows: 1, afterChunk: func(ctx context.Context) {
			once.Do(func() {
				close(held)
				select {
				case <-release:
				case <-ctx.Done():
				}
			})
		}}
	})
	run := rstFirstGeneration(t, s, dsn)
	before := rstCases(t, s)
	rk := rstDo(t, s, http.MethodPost, "/v1/kgs/main/rekeys", "rst-halfway-rekey", `{}`)
	rstOK(t, "the move", rk, http.StatusAccepted)
	id := irwAt(rk.doc, "data", "id").(string)
	select {
	case <-held:
	case <-time.After(60 * time.Second):
		t.Fatalf("the move did not write a chunk: %s", s.errs())
	}
	// the move goes on: a run is refused for it, and so is the rerun; the KG offers neither a deletion nor another move
	busy := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-halfway-run-1", `{"kg":"main","source_id":"src_cases","accept":["first_apply"]}`)
	rstRefusal(t, "a run while the move goes on", busy, "rekey_running", "moved", "rekeys")
	if acts := rstActions(rstDo(t, s, http.MethodGet, "/v1/kgs/main", "").doc); acts["rekey"] || !acts["delete"] {
		t.Errorf("the KG while its move goes on offers %v (the request to delete is taken, the approval waits for the job)", acts)
	}
	if acts := rstActions(rstDo(t, s, http.MethodGet, "/v1/sync-runs/"+run, "").doc); acts["rerun"] {
		t.Errorf("the run offers to be run again while the KG is moved: %v", acts)
	}
	// a request to delete the KG is taken, and its approval waits for the job: it is refused with the way out, and the request is taken back
	tag := rstDo(t, s, http.MethodGet, "/v1/kgs/main", "").header.Get("ETag")
	rstOK(t, "ask for the deletion", rstDo(t, s, http.MethodDelete, "/v1/kgs/main?confirm=main", "", "", "If-Match", tag), http.StatusAccepted)
	if acts := rstActions(rstDo(t, s, http.MethodGet, "/v1/kg-deletions/KD-000001", "").doc); acts["approve"] {
		t.Errorf("the request offers an approval that is refused while the move goes on: %v", acts)
	}
	if refused := rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:approve", "rst-halfway-approve", `{}`); refused.status != http.StatusConflict || !strings.Contains(refused.text, "moved") {
		t.Errorf("the approval while the move goes on: %d %s", refused.status, refused.text)
	}
	rstOK(t, "take the request back", rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:cancel", "rst-halfway-take-back", `{}`), http.StatusOK)
	rstOK(t, "the stop", rstDo(t, s, http.MethodPost, "/v1/kgs/main/rekeys/"+id+":cancel", "rst-halfway-cancel", `{}`), http.StatusAccepted)
	close(release)
	if job := rstPoll(t, s, "/v1/kgs/main/rekeys/"+id, []string{"succeeded", "failed", "canceled"}, "data", "state"); irwAt(job.doc, "data", "state") != "canceled" {
		t.Fatalf("the job that was stopped: %s", job.text)
	}
	// the move was stopped halfway: a run is refused at the start, with the way out, and does not stay applying
	half := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-halfway-run-2", `{"kg":"main","source_id":"src_cases","accept":["first_apply"]}`)
	rstRefusal(t, "a run after the move was stopped", half, "graph_apply_in_progress", "half done", "POST /v1/kgs/{kg}/rekeys")
	if acts := rstActions(rstDo(t, s, http.MethodGet, "/v1/sync-runs/"+run, "").doc); acts["rerun"] {
		t.Errorf("the run offers to be run again while the KG's move is half done: %v", acts)
	}
	if acts := rstActions(rstDo(t, s, http.MethodGet, "/v1/kgs/main", "").doc); !acts["rekey"] {
		t.Errorf("the KG does not offer the move that finishes it: %v", acts)
	}
	if list := rstDo(t, s, http.MethodGet, "/v1/sync-runs?filter[kg][equals]=main&filter[stage][equals]=applying", ""); strings.Contains(list.text, `"stage":"applying"`) {
		t.Errorf("a refused run is in the list as applying: %s", list.text)
	}
	// the move is finished, and the run is taken
	rest := rstDo(t, s, http.MethodPost, "/v1/kgs/main/rekeys", "rst-halfway-rekey-2", `{}`)
	rstOK(t, "the move again", rest, http.StatusAccepted)
	if job := rstPoll(t, s, "/v1/kgs/main/rekeys/"+irwAt(rest.doc, "data", "id").(string), []string{"succeeded", "failed", "canceled"}, "data", "state"); irwAt(job.doc, "data", "state") != "succeeded" {
		t.Fatalf("the job that took it up again: %s", job.text)
	}
	if acts := rstActions(rstDo(t, s, http.MethodGet, "/v1/sync-runs/"+run, "").doc); !acts["rerun"] {
		t.Errorf("the run does not offer to be run again after the move: %v", acts)
	}
	rstSame(t, s, run, before)
	s.irwNone(t)
}

// applyFaults breaks the apply of the runs from the store: the answer of the progress of a staged apply, and what the write of a chunk does (a function that gets the context
// and answers the error), each as the test sets it.
type applyFaults struct {
	mu       sync.Mutex
	progress error
	chunk    func(context.Context) error
}

func (f *applyFaults) setProgress(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.progress = err
}

func (f *applyFaults) setChunk(fn func(context.Context) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chunk = fn
}

// faultedKGs is the store of the KGs the runs write to, with the faults.
type faultedKGs struct {
	ingestsvc.KGs
	f *applyFaults
}

func (k faultedKGs) StagedProgress(ctx context.Context, a graph.StagedApply) (graph.StagedProgress, error) {
	k.f.mu.Lock()
	err := k.f.progress
	k.f.mu.Unlock()
	if err != nil {
		return graph.StagedProgress{}, err
	}
	return k.KGs.StagedProgress(ctx, a)
}

func (k faultedKGs) ApplyStagedChunk(ctx context.Context, a graph.StagedApply, from graph.StagedProgress) (graph.StagedProgress, error) {
	k.f.mu.Lock()
	fn := k.f.chunk
	k.f.mu.Unlock()
	if fn != nil {
		if err := fn(ctx); err != nil {
			return graph.StagedProgress{}, err
		}
	}
	return k.KGs.ApplyStagedChunk(ctx, a, from)
}

// rstFaulted starts a server whose runs write to a faulted store, makes the KG and the source with its file, and gives the faults.
func rstFaulted(t *testing.T) (*irwServer, *applyFaults) {
	t.Helper()
	faults := &applyFaults{}
	s, _ := rstServeTuned(t, "-solo-approval", func(w *wiring) {
		w.wrapKGs = func(k ingestsvc.KGs) ingestsvc.KGs { return faultedKGs{KGs: k, f: faults} }
	})
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-kg-make", `{"name":"main","role":"production"}`), http.StatusCreated)
	rstDefine(t, s, "src_files", rstSource, impMapping("src_files", impFeed("f_src_files", "ds_servers")), "servers.csv", "ds_servers", rstCSV)
	return s, faults
}

// [REQ-1893]
// A run whose apply breaks ends as failed with a cause and never stays applying: when the store fails to write a chunk (the words of the store, and a secret in them, are
// not in the answer), and when it says an apply of the KG is half done that is not the run's (the cause says what to do). The KG is not held by it, and the run is run
// again once the store answers.
func TestRstARunWhoseApplyBreaksEndsAsFailedWithACause(t *testing.T) {
	s, faults := rstFaulted(t)
	faults.setChunk(func(context.Context) error { return errors.New("the store cannot write " + rstStoreLeak) })
	started := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-fault-run-1", `{"kg":"main","source_id":"src_files","accept":["first_apply"]}`)
	rstOK(t, "the run", started, http.StatusAccepted)
	first := irwRunID(t, started)
	end := rstRunEnd(t, s, first)
	if irwAt(end.doc, "data", "stage") != "failed" || irwAt(end.doc, "data", "end", "code") == nil || irwAt(end.doc, "data", "end", "reason") == "" || strings.Contains(end.text, "example-leak-0001") {
		t.Fatalf("the run whose chunk failed: %s", end.text)
	}
	// a half done apply that is not the run's: the same symptom as a move that was stopped
	faults.setChunk(nil)
	faults.setProgress(kernel.Errorf(graph.CodeApplyInProgress, "apply rekey-1 is half done"))
	started = rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-fault-run-2", `{"kg":"main","source_id":"src_files","accept":["first_apply"]}`)
	rstOK(t, "the run on the half done apply", started, http.StatusAccepted)
	second := irwRunID(t, started)
	end = rstRunEnd(t, s, second)
	reason, _ := irwAt(end.doc, "data", "end", "reason").(string)
	if irwAt(end.doc, "data", "stage") != "failed" || irwAt(end.doc, "data", "end", "code") != "graph_apply_in_progress" || !strings.Contains(reason, "POST /v1/kgs/{kg}/rekeys") {
		t.Fatalf("the run on a half done apply: %s", end.text)
	}
	if again := rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+second+":cancel", "rst-fault-cancel-over", `{}`); again.status != http.StatusConflict {
		t.Errorf("a cancel of a run that is over: %d %s", again.status, again.text)
	}
	// the KG is free: nothing is open, so it can be deleted, and the run is taken when the store answers
	if acts := rstActions(rstDo(t, s, http.MethodGet, "/v1/kgs/main", "").doc); !acts["delete"] || !acts["rekey"] {
		t.Errorf("the KG after the failed runs offers %v", acts)
	}
	faults.setProgress(nil)
	again := rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+second+":rerun", "rst-fault-rerun", `{"accept":["first_apply"]}`)
	rstOK(t, "the run again", again, http.StatusAccepted)
	if end := rstRunEnd(t, s, irwRunID(t, again)); irwAt(end.doc, "data", "stage") != "succeeded" {
		t.Errorf("the run once the store answers: %s", end.text)
	}
	s.irwNone(t)
}

// [REQ-1893]
// A run that is canceled while its apply breaks ends as canceled: the cancel is not left asking for ever when the half done apply is not the run's.
func TestRstACancelOfARunWhoseApplyBreaksReachesAnEnd(t *testing.T) {
	s, faults := rstFaulted(t)
	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	faults.setChunk(func(ctx context.Context) error {
		once.Do(func() {
			close(held)
			select {
			case <-release:
			case <-ctx.Done():
			}
			faults.setProgress(kernel.Errorf(graph.CodeApplyInProgress, "apply rekey-1 is half done"))
		})
		return errors.New("the store cannot write " + rstStoreLeak)
	})
	started := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-cancel-run", `{"kg":"main","source_id":"src_files","accept":["first_apply"]}`)
	rstOK(t, "the run", started, http.StatusAccepted)
	id := irwRunID(t, started)
	// the first run of the source waits for its review, as every first run does here: it is confirmed, and its apply begins
	rstPoll(t, s, "/v1/sync-runs/"+id, []string{"awaiting_confirmation"}, "data", "stage")
	rstOK(t, "the confirm", rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+id+":confirm", "rst-cancel-confirm", `{}`), http.StatusAccepted)
	select {
	case <-held:
	case <-time.After(60 * time.Second):
		t.Fatalf("the run did not reach its apply: %s", s.errs())
	}
	rstOK(t, "the cancel", rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+id+":cancel", "rst-cancel-ask", `{}`), http.StatusAccepted)
	close(release)
	end := rstRunEnd(t, s, id)
	if irwAt(end.doc, "data", "stage") != "canceled" || strings.Contains(end.text, "example-leak-0001") {
		t.Fatalf("the run that was canceled while its apply broke: %s", end.text)
	}
	s.irwNone(t)
}

// [REQ-1890] [REQ-1891]
// The production KG is made when another KG exists, and takes runs: the name main is not a clash with the KG made before it, only with another production KG.
func TestRstTheKGCalledMainIsMadeWhenAnotherKGExistsAndTakesRuns(t *testing.T) {
	s := rstServe(t)
	rstOK(t, "make the test KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-main-test", `{"name":"scratch","role":"test"}`), http.StatusCreated)
	made := rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-main-make", `{"name":"main","role":"production"}`)
	rstOK(t, "make main after another KG", made, http.StatusCreated)
	byTarget := rstDo(t, s, http.MethodGet, "/v1/audit-records?filter[action][equals]=kg_created&filter[target_kind][equals]=kg&filter[target_id][equals]="+irwAt(made.doc, "data", "id").(string), "")
	if rows, _ := irwAt(byTarget.doc, "data").([]any); len(rows) != 1 {
		t.Errorf("the audit record of the KG made does not name the KG it is about: %s", byTarget.text)
	}
	if again := rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-main-again", `{"name":"main","role":"production"}`); again.status != http.StatusConflict {
		t.Errorf("a second production KG: %d %s", again.status, again.text)
	}
	rstDefine(t, s, "src_files", rstSource, impMapping("src_files", impFeed("f_src_files", "ds_servers")), "servers.csv", "ds_servers", rstCSV)
	rstReadIn(t, s, "src_files", "src_files")
	one := rstDo(t, s, http.MethodGet, "/v1/kgs/main", "")
	if one.status != http.StatusOK || irwAt(one.doc, "data", "name") != "main" || irwAt(one.doc, "data", "role") != "production" {
		t.Errorf("the KG main: %d %s", one.status, one.text)
	}
	s.irwNone(t)
}

// [REQ-1891]
// The approval that starts the deletion of a KG is refused while a run of the KG is not over, with the run and the way out in the sentence; the actions of the request say
// the same; and once the run is canceled the approval is taken and the KG is deleted.
func TestRstDeletionIsNotApprovedWhileARunOfTheKGIsNotOver(t *testing.T) {
	s := rstServe(t)
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-del-kg", `{"name":"main","role":"production"}`), http.StatusCreated)
	rstDefine(t, s, "src_files", rstSource, impMapping("src_files", impFeed("f_src_files", "ds_servers")), "servers.csv", "ds_servers", rstCSV)
	tag := rstDo(t, s, http.MethodGet, "/v1/kgs/main", "").header.Get("ETag")
	rstOK(t, "ask for the deletion", rstDo(t, s, http.MethodDelete, "/v1/kgs/main?confirm=main", "", "", "If-Match", tag), http.StatusAccepted)
	// a run is started after the request, and waits for its review
	started := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-del-run", `{"kg":"main","source_id":"src_files"}`)
	rstOK(t, "the run", started, http.StatusAccepted)
	id := irwRunID(t, started)
	rstPoll(t, s, "/v1/sync-runs/"+id, []string{"awaiting_confirmation"}, "data", "stage")
	if acts := rstActions(rstDo(t, s, http.MethodGet, "/v1/kg-deletions/KD-000001", "").doc); acts["approve"] {
		t.Errorf("the request offers the approval that is refused: %v", acts)
	}
	refused := rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:approve", "rst-del-approve-1", `{}`)
	if refused.status != http.StatusConflict || !strings.Contains(refused.text, id) || !strings.Contains(refused.text, ":cancel") {
		t.Fatalf("the approval while the run is open: %d %s", refused.status, refused.text)
	}
	rstOK(t, "cancel the run", rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+id+":cancel", "rst-del-cancel", `{}`), http.StatusAccepted)
	if end := rstPoll(t, s, "/v1/sync-runs/"+id, []string{"canceled", "failed", "succeeded"}, "data", "stage"); irwAt(end.doc, "data", "stage") != "canceled" {
		t.Fatalf("the run that was canceled: %s", end.text)
	}
	if acts := rstActions(rstDo(t, s, http.MethodGet, "/v1/kg-deletions/KD-000001", "").doc); !acts["approve"] {
		t.Errorf("the request does not offer the approval once the run is over: %v", acts)
	}
	rstOK(t, "approve", rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:approve", "rst-del-approve-2", `{}`), http.StatusAccepted)
	if gone := rstPoll(t, s, "/v1/kg-deletions/KD-000001", []string{"deleted", "failed"}, "data", "state"); irwAt(gone.doc, "data", "state") != "deleted" {
		t.Errorf("the deletion: %s", gone.text)
	}
	s.irwNone(t)
}

// [REQ-1893]
// A cancel of a run whose computation holds the row of the run for a long time is kept at once (202) and the run ends as canceled within seconds: the ask does not wait for the
// row, and the statement that runs is stopped. (The test makes every update of a computing run sleep, as a step that runs minutes on a large KG does.)
func TestRstACancelOfALongComputationIsKeptAtOnceAndTheRunEndsCanceled(t *testing.T) {
	s, dsn := rstServeTuned(t, "-solo-approval", nil)
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-long-kg", `{"name":"main","role":"production"}`), http.StatusCreated)
	rstDefine(t, s, "src_files", rstSource, impMapping("src_files", impFeed("f_src_files", "ds_servers")), "servers.csv", "ds_servers", rstCSV)
	rstSQL(t, dsn, `CREATE FUNCTION rst_slow() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(60); RETURN NEW; END $$`)
	rstSQL(t, dsn, `CREATE TRIGGER rst_slow BEFORE UPDATE ON sync_run FOR EACH ROW WHEN (OLD.stage = 'computing' AND NEW.stage = 'computing') EXECUTE FUNCTION rst_slow()`)
	started := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-long-run", `{"kg":"main","source_id":"src_files","accept":["first_apply"]}`)
	rstOK(t, "the run", started, http.StatusAccepted)
	id := irwRunID(t, started)
	rstPoll(t, s, "/v1/sync-runs/"+id, []string{"computing"}, "data", "stage")
	time.Sleep(2 * time.Second) // the step that sleeps is under way
	began := time.Now()
	rstOK(t, "the cancel", rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+id+":cancel", "rst-long-cancel", `{}`), http.StatusAccepted)
	end := rstPoll(t, s, "/v1/sync-runs/"+id, []string{"canceled", "failed", "succeeded"}, "data", "stage")
	if irwAt(end.doc, "data", "stage") != "canceled" || time.Since(began) > 30*time.Second {
		t.Errorf("the run that was canceled in a long computation: %s after %s", end.text, time.Since(began))
	}
	s.irwNone(t)
}
