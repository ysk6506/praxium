package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The values of the secrets of two sources whose values of one attribute lose to each other (REQ-744, ADR-0154): the source, the tokens, the
// rows and the names are made up; nothing here reaches past the loopback. Every helper here starts with cfv; they declare no method.

const (
	cfvTokA = "cfv-fake-token-a7d2c91e"
	cfvTokB = "cfv-fake-token-b3f80e64"
)

// cfvAPI is a fake HTTP source on the loopback that answers the dataset of servers (one server, SN-1 of Acme, named name) to the bearer
// token it expects, and 401 to any other request.
func cfvAPI(t *testing.T, token, name string) string {
	t.Helper()
	pgconn.TestInParallel(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.URL.Path != "/v1/servers" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body := `{"asset_id":"` + name + `","serial_number":"SN-1","manufacturer":"Acme"}` + "\n"
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return "127.0.0.1:" + strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)
}

// cfvServed is a development server on the PostgreSQL store with the reading of sources on: its service of the runs and its address.
type cfvServed struct {
	svc  *ingestsvc.Service
	addr string
	errs func() string
}

// cfvServe starts the server with the arguments given after the store's, and stops it when the test ends.
func cfvServe(t *testing.T, dsn string, extra ...string) cfvServed {
	t.Helper()
	d, listeners, cancel := apiDeps(map[string]string{"/dev-token": fakeToken}, nil)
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
	done := make(chan int, 1)
	args := append([]string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token",
		"-store", "postgres", "-store-dsn-file", dsnFile(t, dsn)}, extra...)
	go func() { done <- execute(args, &bytes.Buffer{}, errFile, d) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
		}
	})
	out := cfvServed{errs: errText}
	select {
	case ln := <-listeners:
		out.addr = ln.Addr().String()
	case code := <-done:
		t.Fatalf("the server exited with %d: %s", code, errText())
	case <-time.After(30 * time.Second):
		t.Fatalf("the server did not listen: %s", errText())
	}
	select {
	case out.svc = <-services:
	case <-time.After(30 * time.Second):
		t.Fatalf("the server gave no service of the runs: %s", errText())
	}
	return out
}

// cfvGet is the body of a GET of the API of the server, with the development token.
func cfvGet(t *testing.T, s cfvServed, path string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+s.addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %s %v", path, res.StatusCode, body, err)
	}
	return string(body)
}

// Two HTTP sources name one server with a value that holds the token of each (rank 0 and rank 1): each adapter takes its own token out of
// its records before they are rows, so the name that won, the name that lost, the keys of the records and the words of the source_conflict
// hold the mask, and the record problems the REST route gives, the runs and the log hold neither token.
//
// [REQ-744] [REQ-776] [REQ-774]
func TestCfvTheValuesOfTheSecretsOfTwoSourcesWhoseValuesLoseAreInNoSentenceAndNoAnswer(t *testing.T) {
	hostA, hostB := cfvAPI(t, cfvTokA, "web-"+cfvTokA), cfvAPI(t, cfvTokB, "node-"+cfvTokB+"-x")
	r := srkNewRig(t)
	r.srkDefine(srkHTTPSource("src_a", "http://"+hostA+"/v1", "sec_a"), "src_a")
	r.srkDefine(strings.Replace(srkHTTPSource("src_b", "http://"+hostB+"/v1", "sec_b"), `"adapter":"http"`, `"rank":1,"adapter":"http"`, 1), "src_b")
	r.srkPutToken("sec_a", "src_a", hostA, cfvTokA)
	r.srkPutToken("sec_b", "src_b", hostB, cfvTokB)
	s := cfvServe(t, pgstore.NewTestDatabase(t), "-store-data-dir", r.e.dataDir, "-source-ingestion", "-secrets-key-file", r.keyFile,
		"-instance-name", "praxium-0")
	for _, src := range []string{"src_a", "src_b"} {
		no, err := s.svc.Start(context.Background(), graph.MainAlias, src, []string{ingest.GuardFirstApply})
		if err != nil {
			t.Fatal(err)
		}
		if run := isvAwait(t, s.svc, no); run.Stage != string(ingest.RunSucceeded) {
			t.Fatalf("the run of %s ended as %+v", src, run)
		}
	}
	lost := cfvGet(t, s, "/v1/kgs/main/sources/src_b/record-problems?filter[kind][equals]=source_conflict")
	if !strings.Contains(lost, `"key":"node-***-x"`) || !strings.Contains(lost, `\"node-***-x\" from f_src_b lost to \"web-***\" from f_src_a (dataset ds_servers, key web-***)`) ||
		!strings.Contains(lost, "decided by the rank of the source (src_a of rank 0 before src_b of rank 1)") {
		t.Fatalf("the problems of the source that lost: %s", lost)
	}
	answers := []string{lost, cfvGet(t, s, "/v1/kgs/main/sources/src_a/record-problems"), cfvGet(t, s, "/v1/sync-runs"), s.errs()}
	for _, text := range answers {
		srkNoValue(t, text, cfvTokA, cfvTokB)
	}
}
