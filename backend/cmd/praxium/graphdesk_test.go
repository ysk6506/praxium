package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the graph stores of a server and of the copy of the KGs into them (ADR-0173) over PostgreSQL, the secret store, a source on the
// loopback and a fake FalkorDB. Every helper they add starts with gsd.

// gsdServer is a development server with the roles admin and operator, on PostgreSQL, with the reading of sources, and how to call it.
type gsdServer struct {
	*isvServer
	base string
	errs func() string
	dsn  string
}

// gsdTweak changes the wiring of a server before it starts (nil changes nothing).
type gsdTweak func(*wiring)

// gsdServe starts the server as isvServe does and keeps the address it listens on.
func gsdServe(t *testing.T, dsn string, extra ...string) *gsdServer {
	t.Helper()
	return gsdServeWith(t, dsn, nil, extra...)
}

// gsdServeWith starts the server as gsdServe does, with the wiring changed by tweak.
func gsdServeWith(t *testing.T, dsn string, tweak gsdTweak, extra ...string) *gsdServer {
	t.Helper()
	pgconn.TestInParallel(t)
	d, listeners, cancel := apiDeps(map[string]string{"/dev-token": fakeToken}, nil)
	if tweak != nil {
		tweak(&d)
	}
	files := d.env.ReadFile
	d.env.ReadFile = func(path string) ([]byte, error) {
		if data, err := files(path); err == nil {
			return data, nil
		}
		return os.ReadFile(path)
	}
	d.open = systemOpen
	services := make(chan *ingestsvc.Service, 1)
	d.ingestReady = func(s *ingestsvc.Service) { services <- s }
	errFile, errText := logFile(t)
	s := &isvServer{stop: cancel, done: make(chan int, 1), errs: errText, t: t}
	args := append([]string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token", "-dev-roles", "admin,operator",
		"-store", "postgres", "-store-dsn-file", dsnFile(t, dsn)}, extra...)
	go func() { s.done <- execute(args, &bytes.Buffer{}, errFile, d) }()
	out := &gsdServer{isvServer: s, errs: errText, dsn: dsn}
	select {
	case ln := <-listeners:
		out.base = "http://" + ln.Addr().String()
	case code := <-s.done:
		t.Fatalf("the server exited with %d: %s", code, errText())
	case <-patience(t, 30*time.Second):
		t.Fatalf("the server did not listen: %s", errText())
	}
	if slices.Contains(extra, "-source-ingestion") {
		select {
		case s.svc = <-services:
		case <-patience(t, 30*time.Second):
			t.Fatalf("the server gave no service of the runs: %s", errText())
		}
	}
	t.Cleanup(func() { s.isvStop() })
	return out
}

// gsdCall calls the server; key is the Idempotency-Key ("" sends none). It gives the status and the answer, and keeps the text of every answer in
// seen, so that a test can look for what must not be in one.
func (s *gsdServer) gsdCall(t *testing.T, seen *[]string, method, path, body, key string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, s.base+path, strings.NewReader(body))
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
	if method == http.MethodPatch || method == http.MethodDelete { // a change names the version it read: its ETag, or * for what is not there yet
		req.Header.Set("If-Match", s.gsdTag(t, path))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	*seen = append(*seen, string(raw))
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

// gsdTag is the ETag a read of the path gives now, or * when the read gives none.
func (s *gsdServer) gsdTag(t *testing.T, path string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, s.base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if tag := resp.Header.Get("ETag"); tag != "" {
		return tag
	}
	return "*"
}

func gsdData(out map[string]any) map[string]any {
	d, _ := out["data"].(map[string]any)
	return d
}

func gsdCount(f *falkorsink.Fake, word string) int {
	n := 0
	for _, line := range f.Log() {
		if strings.HasPrefix(line, word) {
			n++
		}
	}
	return n
}

// [REQ-467] [REQ-468] [REQ-469]
// A person registers a FalkorDB through the routes (its password a secret of the secret store), binds the KG main to it, and the run of a source
// copies the KG into the graph of that store: no flag of the server says where. The store is tested (a secret that is not for it is a result
// with a code), the KG says how the copy went, a rebuild writes the graph whole again in the background, a KG taken off its store is copied
// no more, and a store that nothing uses is deleted. The password is in no answer and no log.
func TestGsdAGraphStoreIsRegisteredBoundToAKGAndTheRunCopiesTheKGIntoIt(t *testing.T) {
	src := isvNewSource(t, srkTok1)
	close(src.release)
	r := srkNewRig(t)
	host := "127.0.0.1:" + strconv.Itoa(src.srv.Listener.Addr().(*net.TCPAddr).Port)
	r.srkDefine(srkHTTPSource("src_api", "http://"+host+"/v1", "sec_api"), "src_api")
	r.srkPutToken("sec_api", "src_api", host, srkTok1)
	f := falkorsink.NewFake(t, "reader", fkoPassword)
	// the flags of the server say another FalkorDB, which the KGs without a graph store of their own go to
	fd := falkorsink.NewFake(t, "", fkoPassword)
	pw := putFile(t, t.TempDir(), "falkordb.pw", []byte(fkoPassword+"\n"))
	// the password of the store is a secret for the store falkor-main at the address of the fake, and one for another store
	r.e.secOk("reader\n"+fkoPassword+"\n", "put", "sec_falkor", "-kind", "password", "-data-dir", r.e.dataDir, "-secrets-key-file", r.keyFile,
		"-scope", "falkor-main", "-host", f.Addr())
	r.e.secOk("reader\n"+fkoPassword+"\n", "put", "sec_other", "-kind", "password", "-data-dir", r.e.dataDir, "-secrets-key-file", r.keyFile,
		"-scope", "falkor-other", "-host", f.Addr())
	s := gsdServe(t, pgstore.NewTestDatabase(t), "-store-data-dir", r.e.dataDir, "-source-ingestion", "-secrets-key-file", r.keyFile, "-instance-name", "praxium-0",
		"-falkordb-addr", fd.Addr(), "-falkordb-password-file", pw)
	var seen []string
	call := func(method, path, body, key string) (int, map[string]any) {
		return s.gsdCall(t, &seen, method, path, body, key)
	}

	store := `{"id":"falkor-main","addr":"` + f.Addr() + `","password_secret":"sec_falkor"}`
	if code, out := call("POST", "/v1/graph-stores", store, "key-gsd-0001"); code != http.StatusCreated || gsdData(out)["has_password"] != true {
		t.Fatalf("a store is registered: %d %v", code, out)
	}
	if code, _ := call("POST", "/v1/graph-stores", `{"id":"falkor-gone","addr":"`+f.Addr()+`","password_secret":"sec_gone"}`, "key-gsd-0002"); code != http.StatusUnprocessableEntity ||
		!strings.Contains(seen[len(seen)-1], "there is no secret") {
		t.Fatalf("a secret that is not there is refused: %d %s", code, seen[len(seen)-1])
	}
	if code, out := call("POST", "/v1/graph-stores/falkor-main:test", ``, "key-gsd-0003"); code != http.StatusOK || gsdData(out)["ok"] != true {
		t.Fatalf("a store that can be reached: %d %v", code, out)
	}
	if code, _ := call("POST", "/v1/graph-stores", `{"id":"falkor-other","addr":"`+f.Addr()+`","password_secret":"sec_other"}`, "key-gsd-0004"); code != http.StatusCreated {
		t.Fatalf("a second store: %d", code)
	}
	if code, out := call("PATCH", "/v1/graph-stores/falkor-other", `{"password_secret":"sec_falkor"}`, ""); code != http.StatusOK || gsdData(out)["password_secret"] != "sec_falkor" {
		t.Fatalf("a change: %d %v", code, out)
	}
	if code, out := call("POST", "/v1/graph-stores/falkor-other:test", ``, "key-gsd-0005"); code != http.StatusOK || gsdData(out)["ok"] != false || gsdData(out)["code"] != "falkordb_config_invalid" {
		t.Fatalf("a secret that is not for the store is a result with a code: %d %v", code, out)
	}

	if code, out := call("PATCH", "/v1/kgs/main", `{"graph_store":{"id":"falkor-main"}}`, ""); code != http.StatusOK ||
		gsdData(out)["graph_store"].(map[string]any)["graph"] != "praxium_main" || gsdData(out)["graph_export"].(map[string]any)["ok"] != nil {
		t.Fatalf("main is made and bound: %d %v", code, out)
	}
	if code, out := call("PATCH", "/v1/kgs/main", `{"graph_store":{"id":"falkor-other","graph":"praxium_{kg}"}}`, ""); code != http.StatusOK {
		t.Fatalf("a KG may change its store: %d %v", code, out)
	}
	if code, _ := call("DELETE", "/v1/graph-stores/falkor-other", ``, ""); code != http.StatusConflict {
		t.Fatalf("a store of a KG is not deleted: %d", code)
	}
	if code, _ := call("PATCH", "/v1/kgs/main", `{"graph_store":{"id":"falkor-main"}}`, ""); code != http.StatusOK {
		t.Fatal("main goes back to the first store")
	}

	no, err := s.svc.Start(context.Background(), graph.MainAlias, "src_api", []string{ingest.GuardFirstApply})
	if err != nil {
		t.Fatal(err)
	}
	if run := isvAwait(t, s.svc, no); run.Stage != string(ingest.RunSucceeded) {
		t.Fatalf("the run ended as %+v: %s", run, s.errs())
	}
	// the run is over when it is recorded; the copy follows it, so the state of the KG is waited for
	for i := 0; ; i++ {
		_, out := call("GET", "/v1/kgs/main", ``, "")
		if ex, _ := gsdData(out)["graph_export"].(map[string]any); ex["ok"] != nil {
			break
		}
		if i == 500 {
			t.Fatalf("the copy after the run did not end: %v %s", out, s.errs())
		}
		time.Sleep(20 * time.Millisecond)
	}
	labels := map[string]int{}
	for _, n := range f.Nodes("praxium_main") {
		labels[n.Label]++
	}
	if labels["PhysicalServer"] != 2 {
		t.Fatalf("the run copied the KG into the graph of the store: %v (%v)", labels, f.Graphs())
	}
	code, out := call("GET", "/v1/kgs/main", ``, "")
	ex, _ := gsdData(out)["graph_export"].(map[string]any)
	if code != http.StatusOK || ex["via"] != "graph_store" || ex["ok"] != true || ex["whole"] != true || ex["loaded"] != true || ex["running"] != false || ex["code"] != nil {
		t.Fatalf("the KG says how the copy went: %d %v", code, out)
	}

	before := gsdCount(f, "GRAPH.DELETE")
	if code, out := call("POST", "/v1/kgs/main/graph-store:rebuild", ``, "key-gsd-0006"); code != http.StatusAccepted ||
		gsdData(out)["graph_export"].(map[string]any)["running"] != true {
		t.Fatalf("a rebuild is taken: %d %v", code, out)
	}
	for i := 0; ; i++ {
		_, out := call("GET", "/v1/kgs/main", ``, "")
		if gsdCount(f, "GRAPH.DELETE") > before && gsdData(out)["graph_export"].(map[string]any)["running"] == false {
			break
		}
		if i == 500 {
			t.Fatalf("the rebuild did not end: %v %s", out, s.errs())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(f.Nodes("praxium_main")); n != 2 {
		t.Fatalf("the graph holds the KG again: %d nodes", n)
	}

	if len(fd.Graphs()) != 0 {
		t.Fatalf("a KG with a graph store of its own is not copied by the default of the server: %v", fd.Graphs())
	}
	// taken off its store, the KG follows the flags of the server: it says so, and a rebuild writes it into the other FalkorDB
	code, out = call("PATCH", "/v1/kgs/main", `{"graph_store":null}`, "")
	if ex, _ := gsdData(out)["graph_export"].(map[string]any); code != http.StatusOK || gsdData(out)["graph_store"] != nil || ex["via"] != "server_default" || ex["ok"] != nil {
		t.Fatalf("a KG taken off its store: %d %v", code, out)
	}
	if code, _ := call("POST", "/v1/kgs/main/graph-store:rebuild", ``, "key-gsd-0007"); code != http.StatusAccepted {
		t.Fatalf("a rebuild by the default of the server: %d", code)
	}
	for i := 0; len(fd.Nodes("praxium_main")) != 2; i++ {
		if i == 500 {
			t.Fatalf("the default of the server did not get the KG: %v %s", fd.Graphs(), s.errs())
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, id := range []string{"falkor-main", "falkor-other"} {
		if code, _ := call("DELETE", "/v1/graph-stores/"+id, ``, ""); code != http.StatusOK {
			t.Fatalf("a store that nothing uses is deleted: %s %d", id, code)
		}
	}
	if code, out := call("GET", "/v1/graph-stores", ``, ""); code != http.StatusOK || len(out["data"].([]any)) != 0 {
		t.Fatalf("no store is left: %d %v", code, out)
	}
	fkoNoPassword(t, strings.Join(seen, "\n"), s.errs(), strings.Join(f.Log(), "\n"), strings.Join(fd.Log(), "\n"))
}

// [REQ-467] [REQ-468] [REQ-469]
// The routes need no service of the runs and no flag: a server on PostgreSQL alone registers a store without a password, makes main and binds
// it, copies the KG whole on request (the empty KG too), and a KG taken off its store, with no flag to follow, is copied nowhere and cannot be rebuilt.
func TestGsdTheRoutesNeedNeitherTheServiceOfTheRunsNorAFlag(t *testing.T) {
	f := falkorsink.NewFake(t, "", "")
	s := gsdServe(t, pgstore.NewTestDatabase(t))
	var seen []string
	call := func(method, path, body, key string) (int, map[string]any) {
		return s.gsdCall(t, &seen, method, path, body, key)
	}
	if code, _ := call("POST", "/v1/graph-stores", `{"id":"falkor-main","addr":"`+f.Addr()+`"}`, "key-gsd-0101"); code != http.StatusCreated {
		t.Fatalf("a store: %d", code)
	}
	if code, out := call("POST", "/v1/graph-stores/falkor-main:test", ``, "key-gsd-0102"); code != http.StatusOK || gsdData(out)["ok"] != true {
		t.Fatalf("a store without a password: %d %v", code, out)
	}
	if code, _ := call("POST", "/v1/kgs/other/graph-store:rebuild", ``, "key-gsd-0103"); code != http.StatusNotFound {
		t.Fatalf("a KG that is not there: %d", code)
	}
	if code, _ := call("PATCH", "/v1/kgs/other", `{"graph_store":null}`, ""); code != http.StatusNotFound {
		t.Fatalf("only main is made: %d", code)
	}
	if code, out := call("PATCH", "/v1/kgs/main", `{"graph_store":{"id":"falkor-main","graph":"g_main"}}`, ""); code != http.StatusOK || gsdData(out)["graph_store"].(map[string]any)["graph"] != "g_main" {
		t.Fatalf("main is made and bound to a graph of its own name: %d %v", code, out)
	}
	if code, _ := call("POST", "/v1/kgs/main/graph-store:rebuild", ``, "key-gsd-0104"); code != http.StatusAccepted {
		t.Fatalf("a rebuild: %d", code)
	}
	for i := 0; ; i++ {
		_, out := call("GET", "/v1/kgs/main", ``, "")
		if ex, _ := gsdData(out)["graph_export"].(map[string]any); ex["ok"] == true && ex["running"] == false {
			if ex["graph"] != "g_main" || ex["whole"] != true || ex["loaded"] != true {
				t.Fatalf("the copy of the empty KG: %v", ex)
			}
			break
		}
		if i == 500 {
			t.Fatalf("the rebuild did not end: %v %s", out, s.errs())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code, _ := call("PATCH", "/v1/kgs/main", `{"graph_store":null}`, ""); code != http.StatusOK {
		t.Fatalf("a KG taken off its store: %d", code)
	}
	if code, _ := call("POST", "/v1/kgs/main/graph-store:rebuild", ``, "key-gsd-0105"); code != http.StatusConflict {
		t.Fatalf("a KG that is copied nowhere is not rebuilt: %d", code)
	}
}
