package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the routes of the runs of the sources on a server that serves them (ADR-0135): the source, its token, its rows and the
// names are made up, and nothing here reaches past the loopback. Every helper they add starts with irw.

// irwServer is a development server whose one subject reads and operates, and the address its routes answer at.
type irwServer struct {
	base string
	// token is the access token of the calls; the token of the one development subject when it is empty.
	token string
	errs  func() string
	// seen is the text of every answer the server gave to a call of the test.
	seen strings.Builder
	// stop stops the server and waits for it; it may be called again (a test that starts the server again over the same store calls it first).
	stop func()
}

// irwAnswer is what a call got: the status, the headers, the text and the text read as JSON.
type irwAnswer struct {
	status int
	header http.Header
	text   string
	doc    map[string]any
}

// irwClient is the client of the calls. A call that does not answer fails the test and does not hang it: the limit is the patience of
// the call (irwCall), not a fixed time of the client, which a loaded runner passed while the server was only slow (ADR-0258).
var irwClient = &http.Client{}

// irwServe starts a server with the arguments given after those of the development subject; it is stopped when the test ends.
func irwServe(t *testing.T, args ...string) *irwServer { return irwServeWith(t, nil, args...) }

// irwServeWith is irwServe with a change of the wiring the server is given (nil changes none).
func irwServeWith(t *testing.T, tune func(*wiring), args ...string) *irwServer {
	t.Helper()
	pgconn.TestInParallel(t)
	d, listeners, cancel := apiDeps(map[string]string{"/dev-token": fakeToken}, nil)
	// the clock of the test server stands still, so the bucket of the rate would never fill again: an account would have DefaultRequestBurst calls in all, and a
	// test that polls a run would be refused once the machine made the run slow. No test of this server is about the rate.
	d.callLimits = httpapi.Limits{PerSecond: -1}
	if tune != nil {
		tune(&d)
	}
	files := d.env.ReadFile
	d.env.ReadFile = func(path string) ([]byte, error) {
		if data, err := files(path); err == nil {
			return data, nil
		}
		return os.ReadFile(path)
	}
	d.open = systemOpen
	errFile, errText := logFile(t)
	s := &irwServer{errs: errText}
	done := make(chan int, 1)
	line := append([]string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token",
		"-dev-roles", "viewer,operator"}, args...)
	go func() { done <- execute(line, &bytes.Buffer{}, errFile, d) }()
	select {
	case ln := <-listeners:
		s.base = "http://" + ln.Addr().String()
	case code := <-done:
		t.Fatalf("the server exited with %d: %s", code, errText())
	case <-patience(t, 30*time.Second):
		t.Fatalf("the server did not listen: %s", errText())
	}
	var once sync.Once
	s.stop = func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-patience(t, 20*time.Second):
				t.Error("the server did not stop")
			}
		})
	}
	t.Cleanup(s.stop)
	return s
}

// irwCall makes one call as the subject of the server; the body and the Idempotency-Key are left out when they are empty.
func (s *irwServer) irwCall(t *testing.T, method, path, key, body string) irwAnswer {
	t.Helper()
	var in io.Reader
	if body != "" {
		in = strings.NewReader(body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), patienceTime(t, 20*time.Second))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, in)
	if err != nil {
		t.Fatal(err)
	}
	token := fakeToken
	if s.token != "" {
		token = s.token
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := irwClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	s.seen.Write(raw)
	a := irwAnswer{status: resp.StatusCode, header: resp.Header, text: string(raw)}
	_ = json.Unmarshal(raw, &a.doc)
	return a
}

// irwAt reads the value at the keys of an answer read as JSON, or nil where there is none.
func irwAt(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// irwRunID is the id of the run or the trial an answer is about (R-000007, T-000003), as the path of its address has it.
func irwRunID(t *testing.T, a irwAnswer) string {
	t.Helper()
	id, ok := irwAt(a.doc, "data", "id").(string)
	if !ok || !(strings.HasPrefix(id, "R-") || strings.HasPrefix(id, "T-")) {
		t.Fatalf("no run in the answer: %d %s", a.status, a.text)
	}
	return id
}

// irwAwait waits until the run is over and gives its answer.
func (s *irwServer) irwAwait(t *testing.T, id string) irwAnswer {
	t.Helper()
	var a irwAnswer
	for i := 0; i < 600; i++ { // about 30 seconds
		a = s.irwCall(t, http.MethodGet, "/v1/sync-runs/"+id, "", "")
		if stage, _ := irwAt(a.doc, "data", "stage").(string); a.status == http.StatusOK && ingest.RunStage(stage).Over() {
			return a
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the run %s is not over: %s", id, a.text)
	return a
}

// irwNone checks that no answer the server gave holds a word that must stay in the server: the value and the name of the secret, where the
// source is reached, the name the server holds its runs as, and what a run of a server carries to take it over.
func (s *irwServer) irwNone(t *testing.T, words ...string) {
	t.Helper()
	all := s.seen.String()
	if all == "" {
		t.Fatal("the test made no call")
	}
	for _, w := range append(words, `"owner`, "lease_") {
		if strings.Contains(all, w) {
			t.Errorf("an answer holds %q", w)
		}
	}
	if strings.Contains(s.errs(), srkTok1) {
		t.Error("the log of the server holds the token of the source")
	}
}

// irwUp starts a server of the PostgreSQL store with -source-ingestion over a source of the fake API src_api whose token is the secret
// sec_api. The source holds the reading while hold is true, until the test closes release of the source it gives.
func irwUp(t *testing.T, hold bool) (*irwServer, *isvSource, []string) {
	t.Helper()
	src := isvNewSource(t, srkTok1)
	if !hold {
		close(src.release)
	}
	r := srkNewRig(t)
	host := "127.0.0.1:" + strconv.Itoa(src.srv.Listener.Addr().(*net.TCPAddr).Port)
	r.srkDefine(srkHTTPSource("src_api", "http://"+host+"/v1", "sec_api"), "src_api")
	r.srkPutToken("sec_api", "src_api", host, srkTok1)
	dsn := pgstore.NewTestDatabase(t)
	s := irwServe(t, "-store", "postgres", "-store-dsn-file", dsnFile(t, dsn), "-store-data-dir", r.e.dataDir, "-source-ingestion",
		"-secrets-key-file", r.keyFile, "-instance-name", "irw-owner-0")
	return s, src, []string{srkTok1, "sec_api", host, "127.0.0.1", "irw-owner-0"}
}

// irwWant checks the status and the code of a problem answer.
func irwWant(t *testing.T, what string, a irwAnswer, status int, code string) {
	t.Helper()
	if got, _ := irwAt(a.doc, "code").(string); a.status != status || got != code {
		t.Errorf("%s: %d %s, wanted %d %s", what, a.status, a.text, status, code)
	}
}

// [REQ-716] [REQ-717] [REQ-718] [REQ-719]
// A server started with -source-ingestion serves the routes of the runs over its service: it lists and reads the sources, refuses an
// accept that is no code of a safeguard, starts a run with a 202 and its address, says the same run to the same Idempotency-Key and
// refuses another start of the source with the number of the run it has open, reads and lists the runs, and cancels a run that is going.
// No answer holds the secret, where the source is reached or what the server holds its runs as.
func TestIrwARunIsStartedReadAndCanceledOverTheRoutesOfARealServer(t *testing.T) {
	s, src, secret := irwUp(t, true)
	a := s.irwCall(t, http.MethodGet, "/v1/sources", "", "")
	list, _ := irwAt(a.doc, "data").([]any)
	if a.status != http.StatusOK || len(list) != 1 || irwAt(list[0], "id") != "src_api" || irwAt(list[0], "last_run") != nil {
		t.Fatalf("the sources: %d %s", a.status, a.text)
	}
	a = s.irwCall(t, http.MethodGet, "/v1/sources/src_api", "", "")
	if a.status != http.StatusOK || irwAt(a.doc, "data", "adapter") != "http" || irwAt(a.doc, "meta", "allowed_actions") == nil {
		t.Errorf("the source: %d %s", a.status, a.text)
	}
	irwWant(t, "a source that is not defined", s.irwCall(t, http.MethodGet, "/v1/sources/src_none", "", ""), http.StatusNotFound, "not_found.resource")

	irwWant(t, "an accept that is no code", s.irwCall(t, http.MethodPost, "/v1/sync-runs", "irw-key-0001",
		`{"kg":"main","source_id":"src_api","accept":["nope"]}`), http.StatusBadRequest, "invalid_input.accept_invalid")
	const start = `{"kg":"main","source_id":"src_api"}`
	a = s.irwCall(t, http.MethodPost, "/v1/sync-runs", "irw-key-0002", start)
	id := irwRunID(t, a)
	if a.status != http.StatusAccepted || a.header.Get("Location") != "/v1/sync-runs/"+id || irwAt(a.doc, "data", "source_id") != "src_api" ||
		irwAt(a.doc, "data", "end") != nil {
		t.Fatalf("a start: %d %v %s", a.status, a.header, a.text)
	}
	select {
	case <-src.entered:
	case <-patience(t, 20*time.Second):
		t.Fatal("the run did not read the source")
	}
	again := s.irwCall(t, http.MethodPost, "/v1/sync-runs", "irw-key-0002", start)
	if again.status != http.StatusAccepted || again.header.Get("Idempotent-Replayed") != "true" || irwRunID(t, again) != id || again.header.Get("Location") != a.header.Get("Location") {
		t.Errorf("the same key again: %d %v %s", again.status, again.header, again.text)
	}
	other := s.irwCall(t, http.MethodPost, "/v1/sync-runs", "irw-key-0003", start)
	irwWant(t, "a start of a source with a run open", other, http.StatusConflict, "conflict.ingest_run_open")
	if got, _ := irwAt(other.doc, "params", "run_id").(string); got != id {
		t.Errorf("the run that is open is %v, not %s", irwAt(other.doc, "params", "run_id"), id)
	}

	a = s.irwCall(t, http.MethodGet, "/v1/sync-runs?filter[source_id][equals]=src_api&filter[stage][in]=receiving,computing", "", "")
	if items, _ := irwAt(a.doc, "data").([]any); a.status != http.StatusOK || len(items) != 1 || irwAt(items[0], "id") != id {
		t.Errorf("the runs of the source that are going: %d %s", a.status, a.text)
	}
	a = s.irwCall(t, http.MethodGet, "/v1/sync-runs/"+id, "", "")
	if a.status != http.StatusOK || irwAt(a.doc, "data", "stage") != "receiving" || irwAt(a.doc, "data", "ended_at") != nil {
		t.Errorf("the run that is going: %d %s", a.status, a.text)
	}
	a = s.irwCall(t, http.MethodPost, "/v1/sync-runs/"+id+":cancel", "irw-key-0004", "")
	if a.status != http.StatusAccepted || irwAt(a.doc, "data", "cancel_asked_at") == nil {
		t.Fatalf("a cancel: %d %s", a.status, a.text)
	}
	a = s.irwAwait(t, id)
	if irwAt(a.doc, "data", "stage") != "canceled" || irwAt(a.doc, "data", "end", "code") != "ingest_run_canceled" {
		t.Errorf("a run that was canceled: %s", a.text)
	}
	irwWant(t, "a cancel of a run that is over", s.irwCall(t, http.MethodPost, "/v1/sync-runs/"+id+":cancel", "irw-key-0005", ""), http.StatusConflict,
		"conflict.state_not_allowed")
	irwWant(t, "a run that is not there", s.irwCall(t, http.MethodGet, "/v1/sync-runs/R-099999", "", ""), http.StatusNotFound, "not_found.resource")
	irwWant(t, "a cancel of a run that is not there", s.irwCall(t, http.MethodPost, "/v1/sync-runs/R-099999:cancel", "irw-key-0006", ""), http.StatusNotFound,
		"not_found.resource")
	s.irwNone(t, secret...)
}

// [REQ-716] [REQ-717]
// The first run of a source that no run applied stops at its safeguard and says so as the code of its end, unless its start accepted
// first_apply; the run that accepted it ends well, and the report is the runner's. The source says its last run, and the runs are listed
// newest first, a page at a time.
func TestIrwTheFirstRunOfASourceNeedsItsFirstApplyAcceptedAndTheRunsArePaged(t *testing.T) {
	s, _, secret := irwUp(t, false)
	a := s.irwCall(t, http.MethodPost, "/v1/sync-runs", "irw-key-0011", `{"kg":"main","source_id":"src_api"}`)
	stopped := s.irwAwait(t, irwRunID(t, a))
	if irwAt(stopped.doc, "data", "stage") != "canceled" || irwAt(stopped.doc, "data", "end", "code") != "ingest_guard_stop" {
		t.Fatalf("the first run that accepted nothing: %s", stopped.text)
	}
	a = s.irwCall(t, http.MethodPost, "/v1/sync-runs", "irw-key-0012", `{"kg":"main","source_id":"src_api","accept":["first_apply"]}`)
	accepted := irwRunID(t, a)
	done := s.irwAwait(t, accepted)
	if irwAt(done.doc, "data", "stage") != "succeeded" || irwAt(done.doc, "data", "report", "datasets") == nil ||
		irwAt(irwAt(done.doc, "data", "report", "datasets").([]any)[0], "records") != 2.0 {
		t.Fatalf("the run that accepted its first apply: %s", done.text)
	}
	a = s.irwCall(t, http.MethodGet, "/v1/sources/src_api", "", "")
	if irwAt(a.doc, "data", "last_run", "stage") != "succeeded" || irwAt(a.doc, "data", "last_run", "id") != accepted {
		t.Errorf("the last run of the source: %s", a.text)
	}
	a = s.irwCall(t, http.MethodGet, "/v1/sync-runs?limit=1", "", "")
	first, _ := irwAt(a.doc, "data").([]any)
	cursor, _ := irwAt(a.doc, "meta", "result_complete", "next_cursor").(string)
	if len(first) != 1 || irwAt(first[0], "stage") != "succeeded" || cursor == "" {
		t.Fatalf("the first page of the runs: %s", a.text)
	}
	a = s.irwCall(t, http.MethodGet, "/v1/sync-runs?limit=1&cursor="+cursor, "", "")
	second, _ := irwAt(a.doc, "data").([]any)
	cursor, _ = irwAt(a.doc, "meta", "result_complete", "next_cursor").(string)
	// the page of the last run has no cursor and says it has nothing more (the list reads one run more than the page to know)
	if len(second) != 1 || irwAt(second[0], "stage") != "canceled" || cursor != "" || irwAt(a.doc, "meta", "result_complete", "has_more") != false {
		t.Fatalf("the second page of the runs: %s", a.text)
	}
	a = s.irwCall(t, http.MethodGet, "/v1/sync-runs?filter[stage][equals]=succeeded", "", "")
	if items, _ := irwAt(a.doc, "data").([]any); len(items) != 1 {
		t.Errorf("the runs that succeeded: %s", a.text)
	}
	s.irwNone(t, secret...)
}

// [REQ-716] [REQ-718]
// A server started without -source-ingestion has no service of the runs, and its routes say so with their own code (the service is off,
// which is no missing route), for the reads and for a start alike.
func TestIrwAServerWithoutTheFlagAnswersTheRoutesOfTheRunsThatItHasNoService(t *testing.T) {
	s := irwServe(t)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/v1/sync-runs", ""}, {http.MethodGet, "/v1/sync-runs/R-000001", ""}, {http.MethodGet, "/v1/sources", ""},
		{http.MethodGet, "/v1/sources/src_api", ""}, {http.MethodPost, "/v1/sync-runs", `{"kg":"main","source_id":"src_api"}`},
		{http.MethodPost, "/v1/sync-runs/R-000001:cancel", ""},
	} {
		irwWant(t, c.method+" "+c.path, s.irwCall(t, c.method, c.path, "irw-key-0021", c.body), http.StatusServiceUnavailable, "server.feature_disabled")
	}
}

// [REQ-715]
// The server holds the service the wiring is given, and goes on to give it to the hook the wiring already had; a wiring with no hook, or
// a server that made no service, holds none.
func TestIrwTheServerHoldsTheServiceItIsGiven(t *testing.T) {
	d, held := holdService(wiring{})
	if held() != nil {
		t.Error("a server that made no service holds one")
	}
	svc := &ingestsvc.Service{}
	d.ingestReady(svc)
	if held() != svc {
		t.Error("the server does not hold the service it was given")
	}
	var given *ingestsvc.Service
	d, held = holdService(wiring{ingestReady: func(s *ingestsvc.Service) { given = s }})
	d.ingestReady(svc)
	if given != svc || held() != svc {
		t.Errorf("the hook of the wiring was given %p, the server holds %p", given, held())
	}
}

// [REQ-716]
// The sources of the definitions are read as they are, with no secret, no key and no name looked up: a store that holds none has none,
// and a set that does not compile is a config failure. The secret a source names may be missing.
func TestIrwTheSourcesOfTheDefinitionsAreReadWithoutASecret(t *testing.T) {
	r := srkNewRig(t)
	if got, err := r.kit.Defined(context.Background()); err != nil || got != nil {
		t.Fatalf("a folder with no definitions: %v %v", got, err)
	}
	// a run of such a folder is a failure of config that still says it is not found
	if _, err := r.kit.beginRun(context.Background(), nil); setupClass(err) != ingest.EndConfig || kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Errorf("a run of a folder with no definitions: %v", err)
	}
	r.srkDefine(srkHTTPSource("src_a", "http://127.0.0.1:1/v1", "sec_missing"), "src_a")
	if code, out, errOut := impImport(t, r.e.w, r.e.dataDir, impSource("src_b", "ds_files_b"), impMapping("src_b", impFeed("f_src_b", "ds_files_b"))); code != exitOK {
		t.Fatalf("import: %d %s%s", code, out, errOut)
	}
	got, err := r.kit.Defined(context.Background())
	if err != nil || len(got) != 2 || got[0].ID != "src_a" || got[1].ID != "src_b" || len(r.looked) != 0 {
		t.Fatalf("the sources: %v %v (names looked up: %v)", got, err, r.looked)
	}
	_, items := impItems(t, r.e.w, r.e.dataDir)
	impPut(t, r.e.w, r.e.dataDir, definitions.Change{ItemID: items["mapping/src_a"].ItemID, Kind: ingest.ItemKindMapping, Name: "src_a", SchemaVersion: 1,
		Body: json.RawMessage(`{"version":1,"id":"src_a","feeds":[{"id":"f_x","dataset":"ds_nowhere","object_type":"PhysicalServer","creates_objects":true,"basis":"declared","attributes":[{"attribute":"name","column":"asset_id"}]}]}`)})
	if _, err = r.kit.Defined(context.Background()); ingestsvc.ClassOf(err) != ingest.EndConfig {
		t.Errorf("a set that does not compile: %v", err)
	}
}
