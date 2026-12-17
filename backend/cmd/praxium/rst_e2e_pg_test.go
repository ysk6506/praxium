package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The end-to-end tests of part 1 of "every feature over REST" (ADR-0254), on PostgreSQL and a real server. Each test uses nothing but HTTP calls after the server
// started on a fresh database: no file is written into the data folder, no command of the command line is run. The names, the file and the rows are made up.
// Every helper they add starts with rst.

const rstSource = `{"version":1,"id":"src_files","adapter":"file","connection":{"files":{"ds_servers":"servers.csv"}},
 "datasets":[{"id":"ds_servers","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial_number"},{"name":"manufacturer"}]}]}`

const rstCSV = "asset_id,serial_number,manufacturer\nS-100,SN-1,Example Corp\nS-101,SN-2,Example Corp\n"

// rstServe starts a server for the person of every role the routes of part 1 ask for, with the single approval a test deployment allows, an input folder and no
// source definition.
func rstServe(t *testing.T) *irwServer { return rstServeWith(t, "-solo-approval") }

// rstServeWith is rstServe with the flag of the single approval given or left out (an empty word leaves it out).
func rstServeWith(t *testing.T, solo string) *irwServer {
	s, _ := rstServeTuned(t, solo, nil)
	return s
}

// rstServeTuned is rstServeWith with a change of the wiring of the server and more flags, and it gives the connection string of the database too.
func rstServeTuned(t *testing.T, solo string, tune func(*wiring), more ...string) (*irwServer, string) {
	t.Helper()
	keys := filepath.Join(t.TempDir(), "keys", "master.key")
	data := filepath.Join(t.TempDir(), "data") // the server reads the folder and does not make it: a deployment mounts it (a start flag, ADR-0254 decision 8)
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	dsn := pgstore.NewTestDatabase(t)
	args := []string{"-store", "postgres", "-store-dsn-file", dsnFile(t, dsn), "-store-data-dir", data, "-source-ingestion", "-secrets-key-file", keys,
		"-source-inbox", t.TempDir(), "-instance-name", "rst-owner-0", "-dev-roles", "viewer,operator,editor,approver,admin"}
	if solo != "" {
		args = append(args, solo)
	}
	args = append(args, more...)
	return irwServeWith(t, tune, args...), dsn
}

// rstDo is one call with the headers given (name, value, ...); the body is JSON unless it is nil.
func rstDo(t *testing.T, s *irwServer, method, path, key string, rest ...string) irwAnswer {
	t.Helper()
	body, headers := "", rest
	if len(rest) > 0 {
		body, headers = rest[0], rest[1:]
	}
	var in io.Reader
	if body != "" {
		in = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, s.base+path, in)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	return rstSend(t, s, req)
}

func rstSend(t *testing.T, s *irwServer, req *http.Request) irwAnswer {
	t.Helper()
	resp, err := irwClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	s.seen.Write(raw)
	a := irwAnswer{status: resp.StatusCode, header: resp.Header, text: string(raw)}
	_ = json.Unmarshal(raw, &a.doc)
	return a
}

// rstUpload sends a file as multipart/form-data.
func rstUpload(t *testing.T, s *irwServer, source, key, dataset, name string, content []byte) irwAnswer {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if dataset != "" {
		if err := w.WriteField("dataset", dataset); err != nil {
			t.Fatal(err)
		}
	}
	part, err := w.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(content)
	_ = w.Close()
	req, err := http.NewRequest(http.MethodPost, s.base+"/v1/sources/"+source+"/uploads", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Idempotency-Key", key)
	return rstSend(t, s, req)
}

// rstOK checks the status of an answer.
func rstOK(t *testing.T, what string, a irwAnswer, status int) {
	t.Helper()
	if a.status != status {
		t.Fatalf("%s: %d %s, wanted %d", what, a.status, a.text, status)
	}
}

// rstPoll asks until the answer at path has the value at keys among want.
func rstPoll(t *testing.T, s *irwServer, path string, want []string, keys ...string) irwAnswer {
	t.Helper()
	var a, last irwAnswer
	// the calls of an account are limited and the clock of the test server does not move, so the poll is slow and short
	for i := 0; i < 60; i++ {
		a = rstDo(t, s, http.MethodGet, path, "")
		if a.status == http.StatusTooManyRequests {
			break
		}
		last = a
		got, _ := irwAt(a.doc, keys...).(string)
		for _, w := range want {
			if a.status == http.StatusOK && got == w {
				return a
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("%s did not reach %v: %s", path, want, last.text)
	return a
}

// rstRunEnd waits until the run is over; a run that waits for its review is confirmed, as a person does after reading what it would change.
func rstRunEnd(t *testing.T, s *irwServer, id string) irwAnswer {
	t.Helper()
	over := []string{"succeeded", "failed", "canceled", "discarded"}
	a := rstPoll(t, s, "/v1/sync-runs/"+id, append([]string{"awaiting_confirmation"}, over...), "data", "stage")
	if irwAt(a.doc, "data", "stage") == "awaiting_confirmation" {
		rstOK(t, "the confirm of the run", rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+id+":confirm", "rst-confirm-"+id, `{}`), http.StatusAccepted)
		a = rstPoll(t, s, "/v1/sync-runs/"+id, over, "data", "stage")
	}
	return a
}

// [REQ-1890] [REQ-1891] [REQ-1892] [REQ-1893] [REQ-1894] [REQ-1895] [REQ-1896] [REQ-1897] [REQ-1898] [REQ-1899] [REQ-1900] [REQ-1904]
// Every feature of part 1 runs over REST only, from a database with nothing in it: make the KG, define a file source, put its file in, explore, try the stored
// definitions with no body, run, pause and resume, run again, reset the breaker, move the hash key, stop a copy that does not run, and ask for the deletion of the KG,
// approve it and see the KG gone.
func TestRstEveryFeatureOfPartOneRunsOverRestFromNothing(t *testing.T) {
	s := rstServe(t)
	// 1. the KG is made empty, and the same name is a conflict
	a := rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-kg-create-1", `{"name":"main","role":"production"}`)
	rstOK(t, "make the KG", a, http.StatusCreated)
	if a.header.Get("Location") != "/v1/kgs/"+irwAt(a.doc, "data", "id").(string) || irwAt(a.doc, "data", "hash_key", "generation") != float64(2) || irwAt(a.doc, "data", "deletion") != nil {
		t.Errorf("the KG that was made: %v %s", a.header, a.text)
	}
	if again := rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-kg-create-2", `{"name":"main","role":"production"}`); again.status != http.StatusConflict {
		t.Errorf("the same KG again: %d %s", again.status, again.text)
	}
	if bad := rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-kg-create-3", `{"name":"Bad Name","role":"test"}`); bad.status != http.StatusUnprocessableEntity && bad.status != http.StatusBadRequest {
		t.Errorf("a name that is wrong: %d %s", bad.status, bad.text)
	}
	// 2. a file source and its mapping are defined by the routes of the definitions
	rstOK(t, "define the source", rstDo(t, s, http.MethodPost, "/v1/source-definitions", "rst-src-def-1", rstSource), http.StatusCreated)
	rstOK(t, "define the mapping", rstDo(t, s, http.MethodPost, "/v1/mapping-definitions", "rst-map-def-1", impMapping("src_files", impFeed("f_src_files", "ds_servers"))), http.StatusCreated)
	// 3. the file is uploaded; a file of another form, an unknown dataset and a name that is a path are refused
	if files := rstDo(t, s, http.MethodGet, "/v1/sources/src_files/uploads", ""); files.status != 200 || irwAt(files.doc, "data").([]any)[0].(map[string]any)["present"] != false {
		t.Errorf("the files before the upload: %d %s", files.status, files.text)
	}
	up := rstUpload(t, s, "src_files", "rst-upload-01", "ds_servers", "../../etc/whatever.csv", []byte(rstCSV))
	rstOK(t, "upload", up, http.StatusCreated)
	if irwAt(up.doc, "data", "name") != "servers.csv" || irwAt(up.doc, "data", "replaced") != false || irwAt(up.doc, "data", "size") != float64(len(rstCSV)) || irwAt(up.doc, "data", "format") != "csv" {
		t.Errorf("the uploaded file: %s", up.text)
	}
	if again := rstUpload(t, s, "src_files", "rst-upload-02", "", "servers.csv", []byte(rstCSV)); again.status != http.StatusCreated || irwAt(again.doc, "data", "replaced") != true {
		t.Errorf("the file again: %d %s", again.status, again.text)
	}
	if bin := rstUpload(t, s, "src_files", "rst-upload-03", "ds_servers", "x.csv", []byte("PK\x03\x04\x00\x00")); bin.status != http.StatusUnsupportedMediaType {
		t.Errorf("a file that is no text: %d %s", bin.status, bin.text)
	} else if fix, _ := bin.doc["fix"].(string); !strings.Contains(fix, "NUL") || strings.Contains(fix, "application/json") {
		t.Errorf("the fix of a file with NUL bytes names the file and not the request: %q", fix)
	}
	if other := rstUpload(t, s, "src_files", "rst-upload-04", "ds_other", "x.csv", []byte(rstCSV)); other.status != http.StatusUnprocessableEntity && other.status != http.StatusBadRequest {
		t.Errorf("a dataset the source does not have: %d %s", other.status, other.text)
	}
	if files := rstDo(t, s, http.MethodGet, "/v1/sources/src_files/uploads", ""); irwAt(files.doc, "data").([]any)[0].(map[string]any)["present"] != true {
		t.Errorf("the files after the upload: %s", files.text)
	}
	// 4. the exploration of the source shows the rows of the uploaded file
	ex := rstDo(t, s, http.MethodPost, "/v1/sources/src_files:introspect", "", `{}`)
	if ex.status != http.StatusOK || !strings.Contains(ex.text, "asset_id") {
		t.Errorf("the exploration of the uploaded file: %d %s", ex.status, ex.text)
	}
	// 5. a trial with the source only tries the definitions the server holds
	tr := rstDo(t, s, http.MethodPost, "/v1/trial-ingests", "rst-trial-01", `{"kg":"main","source_id":"src_files"}`)
	rstOK(t, "the trial of the stored source", tr, http.StatusAccepted)
	done := rstPoll(t, s, "/v1/trial-ingests/"+irwAt(tr.doc, "data", "id").(string), []string{"succeeded", "failed"}, "data", "stage")
	if irwAt(done.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the trial: %s", done.text)
	}
	// 6. the run, the pause and the resume, the run again, the reset of the breaker
	run := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-run-01", `{"kg":"main","source_id":"src_files","accept":["first_apply"]}`)
	rstOK(t, "the run", run, http.StatusAccepted)
	first := irwRunID(t, run)
	if end := rstRunEnd(t, s, first); irwAt(end.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the run: %s", end.text)
	}
	paused := rstDo(t, s, http.MethodPost, "/v1/sources/src_files:pause", "rst-pause-01", `{"reason":"the owner of the file asked for a stop"}`)
	if paused.status != http.StatusOK || irwAt(paused.doc, "data", "paused") != true || irwAt(paused.doc, "data", "held") != true {
		t.Fatalf("pause: %d %s", paused.status, paused.text)
	}
	if blocked := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-run-02", `{"kg":"main","source_id":"src_files"}`); blocked.status == http.StatusAccepted {
		t.Errorf("a source that is paused started a run: %s", blocked.text)
	}
	if one := rstDo(t, s, http.MethodGet, "/v1/sources/src_files", ""); irwAt(one.doc, "data", "paused") != true {
		t.Errorf("the source read while paused: %s", one.text)
	}
	resumed := rstDo(t, s, http.MethodPost, "/v1/sources/src_files:resume", "rst-resume-01", `{}`)
	if resumed.status != http.StatusOK || irwAt(resumed.doc, "data", "paused") != false || irwAt(resumed.doc, "data", "held") != false {
		t.Fatalf("resume: %d %s", resumed.status, resumed.text)
	}
	again := rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+first+":rerun", "rst-rerun-01", `{}`)
	rstOK(t, "the run again", again, http.StatusAccepted)
	second := irwRunID(t, again)
	if second == first || irwAt(again.doc, "meta", "rerun_of") != first || again.header.Get("Location") != "/v1/sync-runs/"+second {
		t.Errorf("the run again: %s %v", again.text, again.header)
	}
	if end := rstRunEnd(t, s, second); irwAt(end.doc, "data", "stage") != "succeeded" || irwAt(end.doc, "data", "kg") != irwAt(run.doc, "data", "kg") {
		t.Fatalf("the run again: %s", end.text)
	}
	if reset := rstDo(t, s, http.MethodPost, "/v1/sources/src_files:reset-breaker", "rst-breaker-01", `{}`); reset.status != http.StatusConflict || irwAt(reset.doc, "params", "reason") != "breaker_closed" {
		t.Errorf("reset a breaker that is closed: %d %s", reset.status, reset.text)
	}
	// 7. the hash key moves as a job (the KG has the key of the installation from its start, so nothing is moved), and a copy that does not run cannot be stopped
	rk := rstDo(t, s, http.MethodPost, "/v1/kgs/main/rekeys", "rst-rekey-01", `{}`)
	rstOK(t, "the hash key move", rk, http.StatusAccepted)
	id := irwAt(rk.doc, "data", "id").(string)
	if rk.header.Get("Location") != "/v1/kgs/"+irwAt(rk.doc, "data", "kg").(string)+"/rekeys/"+id {
		t.Errorf("the address of the job: %v", rk.header)
	}
	job := rstPoll(t, s, "/v1/kgs/main/rekeys/"+id, []string{"succeeded", "failed", "canceled"}, "data", "state")
	if irwAt(job.doc, "data", "state") != "succeeded" || irwAt(job.doc, "data", "result", "already") != true {
		t.Errorf("the job: %s", job.text)
	}
	if list := rstDo(t, s, http.MethodGet, "/v1/kgs/main/rekeys", ""); list.status != 200 || len(irwAt(list.doc, "data").([]any)) != 1 {
		t.Errorf("the jobs: %d %s", list.status, list.text)
	}
	if late := rstDo(t, s, http.MethodPost, "/v1/kgs/main/rekeys/"+id+":cancel", "rst-rekey-cancel-1", `{}`); late.status != http.StatusConflict {
		t.Errorf("a stop of a job that is over: %d %s", late.status, late.text)
	}
	if none := rstDo(t, s, http.MethodPost, "/v1/kgs/main/graph-store:cancel", "rst-graph-cancel-1", `{}`); none.status != http.StatusConflict {
		t.Errorf("a stop of a copy that does not run: %d %s", none.status, none.text)
	}
	// 8. the deletion: nothing happens without the name and the tag; the request waits for the approval; the approval deletes the KG
	one := rstDo(t, s, http.MethodGet, "/v1/kgs/main", "")
	rstOK(t, "read the KG", one, http.StatusOK)
	tag := one.header.Get("ETag")
	if hk := irwAt(one.doc, "data", "hash_key", "generation"); hk != float64(2) {
		t.Errorf("the hash key of the KG: %v", hk)
	}
	if r := rstDo(t, s, http.MethodDelete, "/v1/kgs/main?confirm=main", ""); r.status != http.StatusPreconditionRequired {
		t.Errorf("a delete with no tag: %d %s", r.status, r.text)
	}
	if r := rstDo(t, s, http.MethodDelete, "/v1/kgs/main?confirm=other", "", "", "If-Match", tag); r.status != http.StatusBadRequest {
		t.Errorf("a delete with another name: %d %s", r.status, r.text)
	}
	req := rstDo(t, s, http.MethodDelete, "/v1/kgs/main?confirm=main&reason=not+needed", "", "", "If-Match", tag)
	rstOK(t, "ask for the deletion", req, http.StatusAccepted)
	if irwAt(req.doc, "data", "id") != "KD-000001" || irwAt(req.doc, "data", "state") != "awaiting_approval" || irwAt(req.doc, "data", "risk") != "R3" || req.header.Get("Location") != "/v1/kg-deletions/KD-000001" {
		t.Errorf("the request: %v %s", req.header, req.text)
	}
	if still := rstDo(t, s, http.MethodGet, "/v1/kgs/main", ""); still.status != 200 || irwAt(still.doc, "data", "deletion", "id") != "KD-000001" {
		t.Errorf("the KG while the request waits: %d %s", still.status, still.text)
	}
	if dup := rstDo(t, s, http.MethodDelete, "/v1/kgs/main?confirm=main", "", "", "If-Match", rstDo(t, s, http.MethodGet, "/v1/kgs/main", "").header.Get("ETag")); dup.status != http.StatusConflict {
		t.Errorf("a second request: %d %s", dup.status, dup.text)
	}
	ok := rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:approve", "rst-approve-01", `{}`)
	rstOK(t, "approve", ok, http.StatusAccepted)
	gone := rstPoll(t, s, "/v1/kg-deletions/KD-000001", []string{"deleted", "failed"}, "data", "state")
	if irwAt(gone.doc, "data", "state") != "deleted" || irwAt(gone.doc, "data", "ended_at") == nil {
		t.Fatalf("the deletion: %s", gone.text)
	}
	if r := rstDo(t, s, http.MethodGet, "/v1/kgs/main", ""); r.status != http.StatusNotFound {
		t.Errorf("the KG after the deletion: %d %s", r.status, r.text)
	}
	s.irwNone(t)
}

// [REQ-1891]
// Without the single approval of a test deployment, the person who asked for the deletion does not approve it: the approval is refused, the request goes on waiting with its
// approvals still to come, the KG stays, and a request that is taken back leaves the KG as it was and lets a new request be made.
func TestRstDeletionIsNotApprovedByTheOneWhoAskedAndCanBeTakenBack(t *testing.T) {
	s := rstServeWith(t, "")
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-kg-create-2", `{"name":"scratch","role":"test"}`), http.StatusCreated)
	tag := rstDo(t, s, http.MethodGet, "/v1/kgs/scratch", "").header.Get("ETag")
	req := rstDo(t, s, http.MethodDelete, "/v1/kgs/scratch?confirm=scratch", "", "", "If-Match", tag)
	rstOK(t, "ask for the deletion", req, http.StatusAccepted)
	if irwAt(req.doc, "data", "risk") != "R3" || irwAt(req.doc, "data", "approval_requirements") == nil {
		t.Errorf("the request says what it needs: %s", req.text)
	}
	if r := rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:approve", "rst-approve-02", `{}`); r.status < 400 || r.status >= 500 {
		t.Errorf("an approval by the one who asked: %d %s", r.status, r.text)
	}
	if one := rstDo(t, s, http.MethodGet, "/v1/kg-deletions/KD-000001", ""); irwAt(one.doc, "data", "state") != "awaiting_approval" {
		t.Errorf("the request after the refused approval: %s", one.text)
	}
	list := rstDo(t, s, http.MethodGet, "/v1/kgs", "")
	if !strings.Contains(list.text, `"KD-000001"`) {
		t.Errorf("the list of KGs says nothing of the request: %s", list.text)
	}
	back := rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:cancel", "rst-cancel-02", `{}`)
	if back.status != http.StatusOK || irwAt(back.doc, "data", "state") != "canceled" {
		t.Fatalf("take the request back: %d %s", back.status, back.text)
	}
	if r := rstDo(t, s, http.MethodGet, "/v1/kgs/scratch", ""); r.status != http.StatusOK || irwAt(r.doc, "data", "deletion") != nil {
		t.Errorf("the KG after the request was taken back: %d %s", r.status, r.text)
	}
	again := rstDo(t, s, http.MethodDelete, "/v1/kgs/scratch?confirm=scratch", "", "", "If-Match", rstDo(t, s, http.MethodGet, "/v1/kgs/scratch", "").header.Get("ETag"))
	rstOK(t, "a new request", again, http.StatusAccepted)
	if irwAt(again.doc, "data", "id") != "KD-000002" {
		t.Errorf("the new request: %s", again.text)
	}
	s.irwNone(t)
}
