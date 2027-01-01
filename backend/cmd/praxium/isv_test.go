package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the service of the runs in the server (ADR-0134). The source, its token, its rows and the names are made up; nothing here
// reaches past the loopback. Every helper they add starts with isv.

// isvSource is a fake HTTP source on the loopback: the dataset of servers as JSON lines to the bearer token it expects. Until release is
// closed a request waits for it (or for the caller to go away); entered is closed at the first request.
type isvSource struct {
	srv     *httptest.Server
	release chan struct{}
	entered chan struct{}
	once    sync.Once
	// rows are the lines the source gives instead of the two it has (a test sets them before it reads the source).
	rows atomic.Pointer[string]
}

func isvNewSource(t *testing.T, token string) *isvSource {
	t.Helper()
	pgconn.TestInParallel(t)
	s := &isvSource{release: make(chan struct{}), entered: make(chan struct{})}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.once.Do(func() { close(s.entered) })
		select {
		case <-s.release:
		case <-r.Context().Done():
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token || r.URL.Path != "/v1/servers" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body := `{"asset_id":"a1","serial_number":"SN-1","manufacturer":"Acme"}` + "\n" + `{"asset_id":"a2","serial_number":"SN-2","manufacturer":"Acme"}` + "\n"
		if rows := s.rows.Load(); rows != nil {
			body = *rows
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// isvServer is a development server on the PostgreSQL store with the reading of sources on, and its service of the runs.
type isvServer struct {
	svc  *ingestsvc.Service
	stop context.CancelFunc
	done chan int
	errs func() string
	once sync.Once
	code int
	t    *testing.T
}

// isvServe starts a server with the arguments given after the store's; it is stopped when the test ends, if the test did not stop it.
func isvServe(t *testing.T, dsn string, extra ...string) *isvServer {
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
	s := &isvServer{stop: cancel, done: make(chan int, 1), errs: errText, t: t}
	args := append([]string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token",
		"-store", "postgres", "-store-dsn-file", dsnFile(t, dsn)}, extra...)
	go func() { s.done <- execute(args, &bytes.Buffer{}, errFile, d) }()
	select {
	case <-listeners:
	case code := <-s.done:
		t.Fatalf("the server exited with %d: %s", code, errText())
	case <-patience(t, 30*time.Second):
		t.Fatalf("the server did not listen: %s", errText())
	}
	select {
	case s.svc = <-services:
	case <-patience(t, 30*time.Second):
		t.Fatalf("the server gave no service of the runs: %s", errText())
	}
	t.Cleanup(func() { s.isvStop() })
	return s
}

// isvStop stops the server as a stop signal does, waits for it and gives its exit code (-1 when it did not exit); a second call gives the
// same.
func (s *isvServer) isvStop() int {
	s.once.Do(func() {
		s.stop()
		s.code = -1
		select {
		case s.code = <-s.done:
		case <-patience(s.t, 20*time.Second):
		}
	})
	return s.code
}

// isvAwait waits until the run is over and gives it.
func isvAwait(t *testing.T, s *ingestsvc.Service, no int64) ingestsvc.Run {
	t.Helper()
	for i := 0; ; i++ {
		run, err := s.Get(context.Background(), no)
		if err == nil && ingest.RunStage(run.Stage).Over() {
			return run
		}
		if i == 1000 { // 20 seconds
			t.Fatalf("the run %d is not over: %+v %v", no, run, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// [REQ-712] [REQ-714] [REQ-715]
// A server started with -source-ingestion starts a run of an HTTP source on the KG main, which it makes; when the server stops while the
// run reads, the run is left where it is, and the next server of the same -instance-name takes it over when it starts and drives it to
// its end with the secret of the source, without a request.
func TestIsvAServerStartsARunAndTheNextServerOfItsNameEndsIt(t *testing.T) {
	src := isvNewSource(t, srkTok1)
	r := srkNewRig(t)
	host := "127.0.0.1:" + strconv.Itoa(src.srv.Listener.Addr().(*net.TCPAddr).Port)
	r.srkDefine(srkHTTPSource("src_api", "http://"+host+"/v1", "sec_api"), "src_api")
	r.srkPutToken("sec_api", "src_api", host, srkTok1)
	dsn := pgstore.NewTestDatabase(t)
	flags := []string{"-store-data-dir", r.e.dataDir, "-source-ingestion", "-secrets-key-file", r.keyFile, "-instance-name", "praxium-0"}
	first := isvServe(t, dsn, flags...)
	// the first apply of a source stops a run of the service unless its start accepts it (ADR-0130, D5)
	no, err := first.svc.Start(context.Background(), graph.MainAlias, "src_api", []string{ingest.GuardFirstApply})
	if err != nil {
		t.Fatal(err)
	}
	<-src.entered
	if code := first.isvStop(); code != exitOK || !strings.Contains(first.errs(), `"left":"shutdown"`) {
		t.Fatalf("the first server exited with %d and did not leave the run: %s", code, first.errs())
	}
	close(src.release)
	next := isvServe(t, dsn, flags...)
	run := isvAwait(t, next.svc, no)
	if run.Stage != string(ingest.RunSucceeded) || len(run.Report.Datasets) != 1 || run.Report.Datasets[0].Records != 2 || run.KG == "" {
		t.Fatalf("the run taken over ended as %+v", run)
	}
	if !strings.Contains(next.errs(), `"owner":"praxium-0"`) || !strings.Contains(next.errs(), "took over a run") {
		t.Errorf("the next server did not say it took the run over: %s", next.errs())
	}
	if strings.Contains(next.errs(), srkTok1) || strings.Contains(first.errs(), srkTok1) {
		t.Error("a log holds the token of the source")
	}
}

// [REQ-714]
// Each run of the service is judged by the policy of the service and what its start accepted (ADR-0130, D5), and a policy that cannot be
// made gives safeguards that fail the run, never none.
func TestIsvTheServiceJudgesEachRunByThePolicyOfTheServiceAndWhatItsStartAccepted(t *testing.T) {
	first := ingest.GuardReason{Code: ingest.GuardFirstApply}
	if g, ok := serviceGuards(nil)(nil).(*ingest.Safeguard); !ok || !g.Policy.Stops(first) {
		t.Errorf("a run of the service that accepted nothing is not stopped by its first apply: %#v", g)
	}
	if g, ok := serviceGuards(nil)([]string{ingest.GuardFirstApply}).(*ingest.Safeguard); !ok || g.Policy.Stops(first) {
		t.Errorf("a run of the service that accepted its first apply is stopped by it: %#v", g)
	}
	g, ok := serviceGuards(nil)([]string{"not_a_reason"}).(*ingest.Safeguard)
	if !ok {
		t.Fatal("no safeguards for a policy that cannot be made")
	}
	if _, err := g.JudgeRun(context.Background(), ingest.GuardInput{}); err == nil {
		t.Error("the safeguards without a policy let the run go on")
	}
}

// [REQ-715]
// The service of the runs is not started, and the record of runs is not left open, when what it needs is missing: a name to hold the
// runs as, a store of the KGs with the staged apply, a record of runs that opens, a model. A run that cannot begin says its class.
func TestIsvTheServiceIsNotStartedWhenWhatItNeedsIsMissing(t *testing.T) {
	r := srkNewRig(t)
	if _, err := r.kit.Begin(context.Background()); err == nil || ingestsvc.ClassOf(err) != ingest.EndConfig {
		t.Errorf("a run of a folder without sources: %v", err)
	}
	if err := os.MkdirAll(r.e.dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dsn := pgstore.NewTestDatabase(t)
	d, _, _ := apiDeps(map[string]string{"/dsn": dsn, "/nowhere": "host=" + t.TempDir() + "/nosocket dbname=praxium"}, nil)
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}
	opts := func(dsnFile string) serverPlan {
		return serverPlan{opts: serveOptions{store: storePostgres, storeDSNFile: dsnFile, storeDataDir: r.e.dataDir,
			sources: sourceOptions{enabled: true, keyFile: r.keyFile}}}
	}
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	kgs := struct{ ingestsvc.KGs }{}
	log := logger(&bytes.Buffer{})
	noName := d
	noName.hostname = func() (string, error) { return "", errors.New("no name") }
	for _, c := range []struct {
		name string
		d    wiring
		dsn  string
		on   servedStore
		code kernel.Code
	}{
		{"no name", noName, "/dsn", servedStore{store: kgs, reg: reg, log: log}, kernel.CodeInvalidValue},
		{"no staged apply", d, "/dsn", servedStore{store: struct{ graph.Store }{}, reg: reg, log: log}, kernel.CodeInternal},
		{"no record of runs", d, "/nowhere", servedStore{store: kgs, reg: reg, log: log}, ""},
		{"no model", d, "/dsn", servedStore{store: kgs, log: log}, kernel.CodeInvalidValue},
	} {
		closeAll, err := serveSources(context.Background(), opts(c.dsn), c.d, addr, c.on)
		closeAll()
		if err == nil || (c.code != "" && kernel.CodeOf(err) != c.code) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// [REQ-715] [REQ-1291]
// Without -source-ingestion a server has no service of the runs; -instance-name belongs to it and must be a name. The default name is
// the host name and the port the server listens on.
func TestIsvTheServiceIsOnlyWithTheFlagAndItsNameIsChecked(t *testing.T) {
	d, listeners, cancel := apiDeps(map[string]string{"/dev-token": fakeToken}, nil)
	called := false
	d.ingestReady = func(*ingestsvc.Service) { called = true }
	done := make(chan int, 1)
	go func() {
		done <- execute([]string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token"}, &bytes.Buffer{}, &bytes.Buffer{}, d)
	}()
	select {
	case <-listeners:
	case <-patience(t, 10*time.Second):
		t.Fatal("the server did not listen")
	}
	cancel()
	if code := <-done; code != exitOK || called {
		t.Errorf("a server without -source-ingestion: exit %d, service %v", code, called)
	}
	base := serveOptions{store: storePostgres, storeDataDir: "/data", sources: sourceOptions{enabled: true, keyFile: "/key"}}
	for _, c := range []struct {
		name string
		o    func(serveOptions) serveOptions
		want string
	}{
		{"off", func(o serveOptions) serveOptions { o.sources = sourceOptions{instance: "praxium-0"}; return o }, "-instance-name belongs to -source-ingestion"},
		{"a space", func(o serveOptions) serveOptions { o.sources.instance = "pod 0"; return o }, "is not a name"},
		{"too long", func(o serveOptions) serveOptions { o.sources.instance = strings.Repeat("p", 129); return o }, "is not a name"},
		{"a pod", func(o serveOptions) serveOptions { o.sources.instance = "praxium-7d9f-x2:8080"; return o }, ""},
		// REQ-1291: the wait of a stream before its events are applied is from a second to a minute
		{"a stream wait off", func(o serveOptions) serveOptions { o.sources = sourceOptions{streamEvery: 2 * time.Second}; return o }, "-stream-apply-every belongs to -source-ingestion"},
		{"a stream wait too short", func(o serveOptions) serveOptions { o.sources.streamEvery = 100 * time.Millisecond; return o }, "-stream-apply-every"},
		{"a stream wait too long", func(o serveOptions) serveOptions { o.sources.streamEvery = time.Hour; return o }, "-stream-apply-every"},
		{"a stream wait", func(o serveOptions) serveOptions { o.sources.streamEvery = 5 * time.Second; return o }, ""},
	} {
		err := checkSourceFlags(c.o(base))
		if (c.want == "" && err != nil) || (c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want))) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	w := wiring{hostname: func() (string, error) { return "node-3.example.test", nil }}
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}
	if name, err := instanceName("", w, addr); err != nil || name != "node-3.example.test:8080" {
		t.Errorf("the default name: %q %v", name, err)
	}
	if name, err := instanceName("praxium-0", w, addr); err != nil || name != "praxium-0" {
		t.Errorf("the name given: %q %v", name, err)
	}
	for _, host := range []func() (string, error){func() (string, error) { return "", errors.New("no name") }, func() (string, error) { return "bad host", nil }} {
		if _, err := instanceName("", wiring{hostname: host}, addr); kernel.CodeOf(err) != kernel.CodeInvalidValue || !strings.Contains(err.Error(), "-instance-name") {
			t.Errorf("a machine without a usable name: %v", err)
		}
	}
	if name, err := instanceName("", wiring{}, &net.UnixAddr{Name: "/s", Net: "unix"}); err != nil || name == "" || strings.Contains(name, ":") {
		t.Errorf("the system's host name on a socket: %q %v", name, err)
	}
}
