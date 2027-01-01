package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The trial ingests on a server of the PostgreSQL store that reads a fake source (ADR-0245): what a trial reads and shows, what it leaves out of the KG, how it
// gives way to a run, how it is canceled and what is left of it. The source, its token, its rows and the names are made up and nothing reaches past the loopback.
// Every helper they add starts with trl.

// trlServer is a server with the source of irwUp, and the database it runs on.
type trlServer struct {
	*irwServer
	src *isvSource
	db  *sql.DB
	dsn string
	// base is the address the source is read at.
	base string
	// line is what the server was started with, so that a test can start it again over the same store.
	line []string
}

// trlUp starts the server with the roles given (viewer and what follows); the source holds its first request until release is closed when hold is true.
func trlUp(t *testing.T, hold bool, roles string, args ...string) *trlServer {
	t.Helper()
	return trlUpWith(t, nil, hold, roles, args...)
}

// trlUpWith is trlUp with a change of the wiring the server is given (nil changes none).
func trlUpWith(t *testing.T, tune func(*wiring), hold bool, roles string, args ...string) *trlServer {
	t.Helper()
	pgconn.TestInParallel(t)
	src := isvNewSource(t, srkTok1)
	if !hold {
		close(src.release)
	}
	r := srkNewRig(t)
	host := "127.0.0.1:" + strconv.Itoa(src.srv.Listener.Addr().(*net.TCPAddr).Port)
	r.srkDefine(srkHTTPSource("src_api", "http://"+host+"/v1", "sec_api"), "src_api")
	r.srkPutToken("sec_api", "src_api", host, srkTok1)
	dsn := pgstore.NewTestDatabase(t)
	line := append([]string{"-store", "postgres", "-store-dsn-file", dsnFile(t, dsn), "-store-data-dir", r.e.dataDir, "-source-ingestion",
		"-secrets-key-file", r.keyFile, "-instance-name", "trl-owner-0", "-dev-roles", roles}, args...)
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &trlServer{irwServer: irwServeWith(t, tune, line...), src: src, db: db, dsn: dsn, base: "http://" + host + "/v1", line: line}
}

// trlMapping is the item of a candidate that is the mapping of the source as it is in the store.
func trlMapping() string {
	return `{"kind":"mapping","name":"src_api","body":` + impMapping("src_api", impFeed("f_src_api", "ds_servers")) + `}`
}

// trlBody is the start of a trial of src_api with the candidate and the limits (a JSON object text or empty).
func trlBody(items, limits string) string {
	body := `{"kg":"main","source_id":"src_api","candidate":{"items":[` + items + `]}`
	if limits != "" {
		body += `,"limits":` + limits
	}
	return body + `}`
}

// trlFirstRun applies the first run of the source, which makes the KG main.
func (s *trlServer) trlFirstRun(t *testing.T) {
	t.Helper()
	a := s.irwCall(t, http.MethodPost, "/v1/sync-runs", "trl-key-run-0", `{"kg":"main","source_id":"src_api","accept":["first_apply"]}`)
	if done := s.irwAwait(t, irwRunID(t, a)); irwAt(done.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the first run: %s", done.text)
	}
}

// trlAwait waits until the trial is over and gives its answer.
func (s *trlServer) trlAwait(t *testing.T, id string) irwAnswer {
	t.Helper()
	var a irwAnswer
	for i := 0; i < 400; i++ {
		a = s.irwCall(t, http.MethodGet, "/v1/trial-ingests/"+id, "", "")
		if stage, _ := irwAt(a.doc, "data", "stage").(string); a.status == http.StatusOK && (stage == "succeeded" || stage == "failed" || stage == "canceled") {
			return a
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("the trial %s is not over: %s", id, a.text)
	return a
}

// trlStart starts a trial and gives the number it has.
func (s *trlServer) trlStart(t *testing.T, key, body string) (string, irwAnswer) {
	t.Helper()
	a := s.irwCall(t, http.MethodPost, "/v1/trial-ingests", key, body)
	if a.status != http.StatusAccepted {
		return "", a
	}
	id := irwRunID(t, a)
	if a.header.Get("Location") != "/v1/trial-ingests/"+id {
		t.Errorf("the address of the trial: %v", a.header)
	}
	return id, a
}

// trlNo is the number of the trial an id (T-000003) names: the schema of the trial in the database is named by the number.
func trlNo(t *testing.T, id string) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimPrefix(id, "T-"))
	if err != nil || !strings.HasPrefix(id, "T-") {
		t.Fatalf("not the id of a trial: %q", id)
	}
	return n
}

// trlSchemas are the schemas of trials the database has.
func (s *trlServer) trlSchemas(t *testing.T) []string {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(), `SELECT nspname FROM pg_namespace WHERE nspname ~ '^trial_[0-9]+$' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

// trlNoSchemas waits until no schema of a trial is left (the schema is dropped in the transaction that ends the trial, so this is a moment at most).
func (s *trlServer) trlNoSchemas(t *testing.T) {
	t.Helper()
	var left []string
	for i := 0; i < 100; i++ {
		if left = s.trlSchemas(t); len(left) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("the schemas of trials that are over are left: %v", left)
}

// trlFingerprint is a hash of every row of every table of the KGs and of the tables of the runs and the sources: what a trial must not change.
func (s *trlServer) trlFingerprint(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	rows, err := s.db.QueryContext(ctx, `SELECT table_schema, table_name FROM information_schema.tables WHERE table_type = 'BASE TABLE' AND
		(table_schema ~ '^s_[0-9]+$' OR (table_schema = 'public' AND table_name IN ('sync_run', 'source_state', 'source_dataset', 'sync_run_request', 'stream_run'))) ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	var tables [][2]string
	for rows.Next() {
		var sc, name string
		if err := rows.Scan(&sc, &name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, [2]string{sc, name})
	}
	_ = rows.Close()
	sum := sha256.New()
	for _, tb := range tables {
		var h sql.NullString
		q := `SELECT md5(string_agg(to_jsonb(x)::text, ',' ORDER BY to_jsonb(x)::text)) FROM "` + tb[0] + `"."` + tb[1] + `" x`
		if err := s.db.QueryRowContext(ctx, q).Scan(&h); err != nil {
			t.Fatal(err)
		}
		sum.Write([]byte(tb[0] + "." + tb[1] + "=" + h.String + ";"))
	}
	if len(tables) < 10 {
		t.Fatalf("only %d tables were fingerprinted", len(tables))
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// [REQ-1513] [REQ-1514] [REQ-1515] [REQ-1518] [REQ-1519] [REQ-1630]
// A trial runs the flow of a run of the source with the candidate in a schema of its own and shows the report of that run, with the difference it would make and
// the reasons of the safeguards, and what it used; it writes nothing to the KG or to the tables of the runs and the sources, its schema is gone when it is over, and it is read back by
// its address and in the list. A limit cuts a dataset and says so.
func TestTrlATrialReadsASourceAndShowsWhatARunWouldMakeAndLeavesTheKGAlone(t *testing.T) {
	s := trlUp(t, false, "viewer,editor,operator")
	s.trlFirstRun(t)
	before := s.trlFingerprint(t)

	id, a := s.trlStart(t, "trl-key-0001", trlBody(trlMapping(), ""))
	if id == "" {
		t.Fatalf("a start: %d %s", a.status, a.text)
	}
	if irwAt(a.doc, "data", "stage") != "receiving" && irwAt(a.doc, "data", "stage") != "computing" {
		t.Errorf("the stage of a start: %s", a.text)
	}
	if again := s.irwCall(t, http.MethodPost, "/v1/trial-ingests", "trl-key-0001", trlBody(trlMapping(), "")); again.header.Get("Idempotent-Replayed") != "true" || irwRunID(t, again) != id {
		t.Errorf("the same key again: %d %v", again.status, again.header)
	}
	done := s.trlAwait(t, id)
	data := irAtMap(done.doc, "data")
	if data["stage"] != "succeeded" || irwAt(data, "end", "code") != nil || irwAt(data, "candidate", "change_class") != "none" && irwAt(data, "candidate", "change_class") != "mapping" {
		t.Fatalf("a trial that succeeded: %s", done.text)
	}
	ds, _ := irwAt(data, "report", "datasets").([]any)
	if len(ds) != 1 || irwAt(ds[0], "records") != 2.0 || irwAt(ds[0], "coverage") != "complete" || irwAt(data, "report", "diff", "fingerprint") == nil {
		t.Errorf("the report is the one of a run, with its difference: %s", done.text)
	}
	if _, ok := data["guard"].([]any); !ok || strings.Contains(done.text, "unchecked") || strings.Contains(done.text, "kg_difference") {
		t.Errorf("the safeguards judged the difference and nothing is left unchecked: %s", done.text)
	}
	if irwAt(data, "used", "records") != 2.0 || irwAt(data, "used", "requests") == 0.0 || irwAt(data, "used", "limit_reached") != nil ||
		irwAt(data, "reads").([]any)[0].(map[string]any)["because"] != "first_read" || len(data["possible_overlaps"].([]any)) != 0 ||
		irwAt(data, "ended_at") == nil || irwAt(data, "expires_at") == nil {
		t.Errorf("what it used: %s", done.text)
	}
	s.trlNoSchemas(t)
	if after := s.trlFingerprint(t); after != before {
		t.Error("a trial changed the KG or a table of the runs or the sources")
	}

	// a limit cuts the dataset and the trial says so, and a read of the whole is asked for in the words of the request
	id2, a := s.trlStart(t, "trl-key-0002", `{"kg":"main","source_id":"src_api","read":"full","candidate":{"items":[`+trlMapping()+`]},"limits":{"max_records":1}}`)
	if id2 == "" {
		t.Fatalf("a start with a limit: %d %s", a.status, a.text)
	}
	cut := irAtMap(s.trlAwait(t, id2).doc, "data")
	cds, _ := irwAt(cut, "report", "datasets").([]any)
	if cut["stage"] != "succeeded" || irwAt(cut, "used", "limit_reached") != "records" || len(cds) != 1 || irwAt(cds[0], "records") != 1.0 || irwAt(cds[0], "coverage") != "seen_only" ||
		irwAt(cut, "reads").([]any)[0].(map[string]any)["because"] != "full_requested" {
		t.Errorf("a trial that a limit cut: %v", cut)
	}
	a = s.irwCall(t, http.MethodGet, "/v1/trial-ingests?filter[stage][equals]=succeeded", "", "")
	if list, _ := irwAt(a.doc, "data").([]any); a.status != http.StatusOK || len(list) != 2 || irwAt(list[0], "id") != irwAt(irAtMap(s.irwCall(t, http.MethodGet, "/v1/trial-ingests/"+id2, "", "").doc, "data"), "id") {
		t.Errorf("the list of the trials: %s", a.text)
	}
	if after := s.trlFingerprint(t); after != before {
		t.Error("the second trial changed the KG or a table of the runs or the sources")
	}
	s.trlNoSchemas(t)
	irwWant(t, "a source that is not there", func() irwAnswer {
		return s.irwCall(t, http.MethodPost, "/v1/trial-ingests", "trl-key-0003", strings.ReplaceAll(trlBody(trlMapping(), ""), `"src_api"`, `"src_none"`))
	}(), http.StatusUnprocessableEntity, "invalid_input.field")
	s.irwNone(t, srkTok1, "sec_api", "trl-owner-0")
}

func irAtMap(doc map[string]any, key string) map[string]any {
	m, _ := doc[key].(map[string]any)
	return m
}

// [REQ-1516]
// A candidate that changes how the source is reached needs run_sources besides edit_definitions: an editor alone is refused, and so before the KG is looked at.
// A candidate that keeps the connection is allowed to an editor, which inspects sources.
func TestTrlACandidateThatChangesTheConnectionNeedsToRunSources(t *testing.T) {
	s := trlUp(t, false, "viewer,editor")
	moved := `{"kind":"source","name":"src_api","body":` + srkHTTPSource("src_api", "http://other.example.test/v1", "sec_api") + `}`
	irwWant(t, "a changed connection", s.irwCall(t, http.MethodPost, "/v1/trial-ingests", "trl-key-0011", trlBody(moved, "")), http.StatusForbidden, "permission.role_missing")
	irwWant(t, "a KG that is not there", s.irwCall(t, http.MethodPost, "/v1/trial-ingests", "trl-key-0012", trlBody(trlMapping(), "")), http.StatusNotFound, "not_found.resource")
	if left := s.trlSchemas(t); len(left) != 0 {
		t.Errorf("a refused trial left schemas: %v", left)
	}
	s.irwNone(t, srkTok1, "sec_api")
}

// [REQ-1515] [REQ-1517]
// A source has one trial at a time; a cancel ends the trial as canceled and drops its schema at once; a source with a run that is not over is not tried, and a trial
// gives way to a run that starts (it ends canceled with ingest_trial_preempted) without the run being touched.
func TestTrlATrialIsCanceledAndGivesWayToARunWithoutAffectingIt(t *testing.T) {
	s := trlUp(t, true, "viewer,editor,operator")
	run := s.irwCall(t, http.MethodPost, "/v1/sync-runs", "trl-key-0021", `{"kg":"main","source_id":"src_api","accept":["first_apply"]}`)
	first := irwRunID(t, run)
	select {
	case <-s.src.entered:
	case <-patience(t, 20*time.Second):
		t.Fatal("the run did not read the source")
	}
	irwWant(t, "a trial of a source with a run open", s.irwCall(t, http.MethodPost, "/v1/trial-ingests", "trl-key-0022", trlBody(trlMapping(), "")), http.StatusConflict,
		"conflict.ingest_run_open")
	s.irwCall(t, http.MethodPost, "/v1/sync-runs/"+first+":cancel", "trl-key-0023", "")
	if end := s.irwAwait(t, first); irwAt(end.doc, "data", "stage") != "canceled" {
		t.Fatalf("the run that was canceled: %s", end.text)
	}

	id, a := s.trlStart(t, "trl-key-0024", trlBody(trlMapping(), ""))
	if id == "" {
		t.Fatalf("a trial of a source with no run open: %d %s", a.status, a.text)
	}
	irwWant(t, "a second trial of the source", s.irwCall(t, http.MethodPost, "/v1/trial-ingests", "trl-key-0025", trlBody(trlMapping(), "")), http.StatusTooManyRequests,
		"rate_limited.concurrency")
	if got := s.trlSchemas(t); len(got) != 1 || got[0] != "trial_"+strconv.Itoa(trlNo(t, id)) {
		t.Fatalf("the schema of the trial that runs: %v", got)
	}
	a = s.irwCall(t, http.MethodPost, "/v1/trial-ingests/"+id+":cancel", "trl-key-0026", "")
	if a.status != http.StatusAccepted || irwAt(a.doc, "data", "cancel_asked") != true {
		t.Fatalf("a cancel: %d %s", a.status, a.text)
	}
	ended := s.trlAwait(t, id)
	if irwAt(ended.doc, "data", "stage") != "canceled" || irwAt(ended.doc, "data", "end", "code") != "ingest_trial_canceled" {
		t.Errorf("a trial that was canceled: %s", ended.text)
	}
	s.trlNoSchemas(t)

	// a trial that is reading when a run of its source starts gives way to it; the run goes on and ends as it would have
	id, a = s.trlStart(t, "trl-key-0027", trlBody(trlMapping(), ""))
	if id == "" {
		t.Fatalf("a trial: %d %s", a.status, a.text)
	}
	run = s.irwCall(t, http.MethodPost, "/v1/sync-runs", "trl-key-0028", `{"kg":"main","source_id":"src_api","accept":["first_apply"]}`)
	second := irwRunID(t, run)
	gave := s.trlAwait(t, id)
	if irwAt(gave.doc, "data", "stage") != "canceled" || irwAt(gave.doc, "data", "end", "code") != "ingest_trial_preempted" {
		t.Errorf("a trial that gave way to a run: %s", gave.text)
	}
	s.trlNoSchemas(t)
	close(s.src.release)
	done := s.irwAwait(t, second)
	ds, _ := irwAt(done.doc, "data", "report", "datasets").([]any)
	if irwAt(done.doc, "data", "stage") != "succeeded" || len(ds) != 1 || irwAt(ds[0], "records") != 2.0 {
		t.Errorf("the run that the trial gave way to: %s", done.text)
	}
	s.irwNone(t, srkTok1, "sec_api", "trl-owner-0")
}

// [REQ-1519]
// The limits of the server are the flags it was given, and a request is held to the caps: the features say them, and a start that asks for more is refused.
func TestTrlTheLimitsAreTheFlagsOfTheServerAndTheRequestIsHeldToTheCaps(t *testing.T) {
	s := trlUp(t, false, "viewer,editor,operator", "-trial-max-requests", "10", "-trial-max-requests-cap", "20", "-trial-max-records", "5", "-trial-max-concurrent", "1")
	a := s.irwCall(t, http.MethodGet, "/v1/capabilities", "", "")
	var found map[string]any
	for _, f := range irwAt(a.doc, "data", "features").([]any) {
		if irwAt(f, "id") == "trial_ingests" {
			found = f.(map[string]any)
		}
	}
	if found == nil || irwAt(found, "limits", "max_requests") != 10.0 || irwAt(found, "limits", "max_requests_cap") != 20.0 || irwAt(found, "limits", "max_records") != 5.0 ||
		irwAt(found, "limits", "max_concurrent") != 1.0 || irwAt(found, "limits", "max_seconds_cap") != 600.0 {
		t.Errorf("the feature: %v", found)
	}
	s.trlFirstRun(t)
	if r := s.irwCall(t, http.MethodPost, "/v1/trial-ingests", "trl-key-0031", trlBody(trlMapping(), `{"max_requests":21}`)); r.status != http.StatusBadRequest && r.status != http.StatusUnprocessableEntity {
		t.Errorf("a request over the cap: %d %s", r.status, r.text)
	}
	id, a := s.trlStart(t, "trl-key-0032", trlBody(trlMapping(), ""))
	if id == "" {
		t.Fatalf("a start: %d %s", a.status, a.text)
	}
	if used := irAtMap(s.trlAwait(t, id).doc, "data"); irwAt(used, "limits", "max_requests") != 10.0 || irwAt(used, "limits", "max_records") != 5.0 {
		t.Errorf("the limits of a trial that named none: %v", used)
	}
}
