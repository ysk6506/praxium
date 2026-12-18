package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// [REQ-1966] [REQ-1967]
// The conflict of a KG name that exists and the refusal of an approval while a run of the KG is not over each say their own way out in the fix, not the general fix of a
// conflict: the first names the KG to read, the second names the run to cancel; and a trial with no source says in short that source_id is required (REQ-1967).
func TestGatTheConflictsOfAKGSayTheirOwnFixAndATrialWithNoSourceSaysSourceIDIsRequired(t *testing.T) {
	s := rstServe(t)
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "gat-fix-kg-1", `{"name":"main","role":"production"}`), http.StatusCreated)
	dup := rstDo(t, s, http.MethodPost, "/v1/kgs", "gat-fix-kg-2", `{"name":"main","role":"production"}`)
	if dup.status != http.StatusConflict || !strings.Contains(fmt.Sprint(irwAt(dup.doc, "fix")), "GET /v1/kgs/main") || strings.Contains(dup.text, "allowed_actions") {
		t.Errorf("the name that exists: %d %s", dup.status, dup.text)
	}
	rstDefine(t, s, "src_files", rstSource, impMapping("src_files", impFeed("f_src_files", "ds_servers")), "servers.csv", "ds_servers", rstCSV)
	tag := rstDo(t, s, http.MethodGet, "/v1/kgs/main", "").header.Get("ETag")
	rstOK(t, "ask for the deletion", rstDo(t, s, http.MethodDelete, "/v1/kgs/main?confirm=main", "", "", "If-Match", tag), http.StatusAccepted)
	id := gatStart(t, s, "src_files")
	gatStage(t, s, id, "awaiting_confirmation")
	refused := rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:approve", "gat-fix-approve", `{}`)
	fix := fmt.Sprint(irwAt(refused.doc, "fix"))
	if refused.status != http.StatusConflict || !strings.Contains(fix, "/v1/sync-runs/"+id+":cancel") || strings.Contains(refused.text, "allowed_actions") {
		t.Errorf("the approval while the run is open: %d %s", refused.status, refused.text)
	}
	rekey := rstDo(t, s, http.MethodPost, "/v1/kgs/main/rekeys", "gat-fix-rekey", `{}`)
	if rekey.status != http.StatusConflict || !strings.Contains(fmt.Sprint(irwAt(rekey.doc, "fix")), "/v1/sync-runs/"+id+":cancel") || strings.Contains(rekey.text, "allowed_actions") {
		t.Errorf("the rekey while the run is open: %d %s", rekey.status, rekey.text)
	}
	trial := rstDo(t, s, http.MethodPost, "/v1/trial-ingests", "gat-fix-trial", `{"kg":"main"}`)
	if trial.status != http.StatusUnprocessableEntity || !strings.Contains(trial.text, "source_id is required") || strings.Contains(trial.text, "to lay over the head") {
		t.Errorf("a trial with no source: %d %s", trial.status, trial.text)
	}
	s.irwNone(t)
}
