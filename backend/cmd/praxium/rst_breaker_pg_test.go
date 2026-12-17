package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// The breaker and the pause of a source over REST (ADR-0254 decision 6): what the source says is what the server holds now, the actions that may be taken follow it, and a
// reset closes an open breaker. The breaker is in the memory of the server and is closed again by a restart (decision 6); the pause is kept with the holds.

func rstActions(doc any) map[string]bool {
	out := map[string]bool{}
	list, _ := irwAt(doc, "meta", "allowed_actions").([]any)
	for _, a := range list {
		m := a.(map[string]any)
		out[m["action"].(string)], _ = m["allowed"].(bool)
	}
	return out
}

// [REQ-1898] [REQ-1899] [REQ-1900]
// A source whose runs fail again and again is cut off: the source says until when, the reset is offered and does close it, and what the source says afterwards is that it
// is open no more. A pause is offered when the source runs and the resume when it is paused, and a run that is over offers to be run again.
func TestRstSourceStatusFollowsTheBreakerAndThePause(t *testing.T) {
	s := rstServe(t)
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-kg-make", `{"name":"main","role":"production"}`), http.StatusCreated)
	rstOK(t, "define the source", rstDo(t, s, http.MethodPost, "/v1/source-definitions", "rst-src-define", rstSource), http.StatusCreated)
	rstOK(t, "define the mapping", rstDo(t, s, http.MethodPost, "/v1/mapping-definitions", "rst-map-define", impMapping("src_files", impFeed("f_src_files", "ds_servers"))), http.StatusCreated)
	// the file is not there: every run fails
	var last string
	for i := 1; i <= 5; i++ {
		run := rstDo(t, s, http.MethodPost, "/v1/sync-runs", fmt.Sprintf("rst-fail-%d", i), `{"kg":"main","source_id":"src_files","accept":["first_apply"]}`)
		rstOK(t, "a run with no file", run, http.StatusAccepted)
		last = irwRunID(t, run)
		if end := rstRunEnd(t, s, last); irwAt(end.doc, "data", "stage") != "failed" {
			t.Fatalf("run %d of a source with no file: %s", i, end.text)
		}
	}
	over := rstDo(t, s, http.MethodGet, "/v1/sync-runs/"+last, "")
	if acts := rstActions(over.doc); acts["rerun"] || acts["cancel"] {
		t.Errorf("the actions of a run that is over while its source is cut off: %v %s", acts, over.text)
	}
	cut := rstDo(t, s, http.MethodGet, "/v1/sources/src_files", "")
	if irwAt(cut.doc, "data", "breaker_open_until") == nil {
		t.Fatalf("the source says its breaker is closed after five failures: %s", cut.text)
	}
	if acts := rstActions(cut.doc); !acts["reset-breaker"] || !acts["pause"] || acts["resume"] || acts["start"] {
		t.Errorf("the actions of a source that is cut off: %v", acts)
	}
	blocked := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-blocked", `{"kg":"main","source_id":"src_files"}`)
	if blocked.status != http.StatusConflict || irwAt(blocked.doc, "params", "reason") != "breaker_open" || !strings.Contains(blocked.text, "breaker") {
		t.Errorf("a source that is cut off started a run, or the refusal does not say why: %d %s", blocked.status, blocked.text)
	}
	reset := rstDo(t, s, http.MethodPost, "/v1/sources/src_files:reset-breaker", "rst-reset", `{}`)
	if reset.status != http.StatusOK || irwAt(reset.doc, "meta", "breaker_was_open") != true || irwAt(reset.doc, "data", "breaker_open_until") != nil {
		t.Fatalf("the reset of an open breaker: %d %s", reset.status, reset.text)
	}
	if acts := rstActions(reset.doc); acts["reset-breaker"] {
		t.Errorf("a reset is offered for a breaker that is closed: %v", acts)
	}
	if again := rstDo(t, s, http.MethodPost, "/v1/sources/src_files:reset-breaker", "rst-reset-2", `{}`); again.status != http.StatusConflict || irwAt(again.doc, "params", "reason") != "breaker_closed" {
		t.Errorf("the second reset of a closed breaker: %d %s", again.status, again.text)
	}
	if acts := rstActions(rstDo(t, s, http.MethodGet, "/v1/sync-runs/"+last, "").doc); !acts["rerun"] || acts["cancel"] {
		t.Errorf("the actions of a run that is over once the breaker is closed: %v", acts)
	}
	// the pause
	paused := rstDo(t, s, http.MethodPost, "/v1/sources/src_files:pause", "rst-pause", `{}`)
	if acts := rstActions(paused.doc); irwAt(paused.doc, "data", "paused") != true || acts["pause"] || !acts["resume"] {
		t.Errorf("the source after the pause: %v %s", acts, paused.text)
	}
	one := rstDo(t, s, http.MethodGet, "/v1/sources/src_files", "")
	if acts := rstActions(one.doc); irwAt(one.doc, "data", "paused") != true || acts["pause"] || !acts["resume"] || acts["start"] {
		t.Errorf("the source read while it is paused: %v %s", acts, one.text)
	}
	if again := rstDo(t, s, http.MethodPost, "/v1/sources/src_files:pause", "rst-pause-2", `{}`); again.status != http.StatusConflict || irwAt(again.doc, "params", "reason") != "already_paused" {
		t.Errorf("the pause of a source that is paused: %d %s", again.status, again.text)
	}
	if held := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-held", `{"kg":"main","source_id":"src_files"}`); held.status != http.StatusConflict || irwAt(held.doc, "params", "reason") != "held" {
		t.Errorf("a run of a source that is paused: %d %s", held.status, held.text)
	}
	resumed := rstDo(t, s, http.MethodPost, "/v1/sources/src_files:resume", "rst-resume", `{}`)
	if acts := rstActions(resumed.doc); irwAt(resumed.doc, "data", "paused") != false || !acts["pause"] || acts["resume"] || !acts["start"] {
		t.Errorf("the source after the resume: %v %s", acts, resumed.text)
	}
	if again := rstDo(t, s, http.MethodPost, "/v1/sources/src_files:resume", "rst-resume-2", `{}`); again.status != http.StatusConflict || irwAt(again.doc, "params", "reason") != "not_paused" {
		t.Errorf("the resume of a source that is not paused: %d %s", again.status, again.text)
	}
	// the file comes, and the run succeeds now the breaker is closed
	rstOK(t, "upload", rstUpload(t, s, "src_files", "rst-up-file", "ds_servers", "servers.csv", []byte(rstCSV)), http.StatusCreated)
	run := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-run-ok", `{"kg":"main","source_id":"src_files","accept":["first_apply"]}`)
	rstOK(t, "the run after the reset", run, http.StatusAccepted)
	if end := rstRunEnd(t, s, irwRunID(t, run)); irwAt(end.doc, "data", "stage") != "succeeded" {
		t.Errorf("the run after the reset: %s", end.text)
	}
	s.irwNone(t)
}
