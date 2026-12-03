package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of the commands that ask a running server about the definitions it holds (ADR-0162), against a server the test makes up, and of
// what a server that reads no folder says. The answers are made up. Every helper and type they add starts with rld.

// rldAnswers is a made-up server of the two routes of the definitions: what it answers, and what it was asked.
type rldAnswers struct {
	mu     sync.Mutex
	status string
	asked  []string
}

func (a *rldAnswers) rldServe(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.asked = append(a.asked, r.Method+" "+r.URL.Path+" key="+r.Header.Get("Idempotency-Key")+" auth="+r.Header.Get("Authorization"))
		body := a.status
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":` + body + `,"meta":{"trace_id":"tr-rld"}}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

const (
	rldHeldAnswer = `{"definition_store":"file","held":{"set_no":12,"set_hash":"cdcdcdcdcdcd"},"head":{"set_no":13,"set_hash":"abababababab"},
	  "failure":{"code":"kgs_not_added","message":"a KG could not be brought to the set"},"checked_at":"2030-01-02T03:04:05Z",
	  "kgs":[{"kg":"kg-1","name":"main","applied_set_no":12,"applied_set_hash":"cdcdcdcdcdcd","from_seq":41,"state":"followed","reason":null},
	         {"kg":"kg-2","name":"lab","applied_set_no":11,"applied_set_hash":"efefefefefef","from_seq":0,"state":"follow_pending","reason":"follow_pending: the run 31 is not over"}]}`
	rldNoneAnswer   = `{"definition_store":"none","held":{"set_no":0,"set_hash":"0101010101"},"head":{"set_no":0,"set_hash":"0101010101"},"failure":null,"kgs":[],"checked_at":null}`
	rldBrokenAnswer = `{"definition_store":"file","held":{"set_no":3,"set_hash":"0303030303"},"head":null,"failure":{"code":"definitions_unusable","message":"the file is damaged"},"kgs":[],"checked_at":null}`
)

// [REQ-797] [REQ-796]
// definitions status says what the server holds in a line, and a line for each KG with its set, the change it writes with it from and why
// it does not follow; a server that reads no definitions and a head that cannot be used are said as such, and --json gives the answer as it
// is. A command line that is not right is a usage error, and a server that cannot be reached is said. model apply with -endpoint asks the
// server to follow once it merged, with an Idempotency-Key and the token; a server that keeps another set fails the command, which says the
// definitions are stored, and with --json it prints its JSON alone.
func TestRldTheCommandsSayWhatAServerHoldsOfTheDefinitions(t *testing.T) {
	d := modelWiring(t)
	answers := &rldAnswers{status: rldHeldAnswer}
	endpoint := answers.rldServe(t)
	run := func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := execute(args, &out, &errOut, d)
		return code, out.String(), errOut.String()
	}
	code, out, errOut := run("definitions", "status", "--endpoint", endpoint, "--token", fakeToken)
	if code != exitOK || !strings.Contains(out, "the server holds D-12 (cdcdcdcd); it read D-13 and keeps the set it holds (kgs_not_added: a KG could not be brought to the set)") ||
		!strings.Contains(out, "KG main writes with D-12 from change 41: followed\n") || !strings.Contains(out, "KG lab writes with D-11: follow_pending (the run 31 is not over)") {
		t.Fatalf("definitions status: %d\n%s%s", code, out, errOut)
	}
	for _, c := range [][2]string{{rldNoneAnswer, "it reads no definitions and has nothing to follow"}, {rldBrokenAnswer, "the head cannot be used (definitions_unusable: the file is damaged)"}} {
		answers.mu.Lock()
		answers.status = c[0]
		answers.mu.Unlock()
		if code, out, errOut := run("definitions", "status", "--endpoint", endpoint); code != exitOK || !strings.Contains(out, c[1]) {
			t.Errorf("definitions status of %s: %d %s%s", c[1], code, out, errOut)
		}
	}
	if code, out, _ := run("definitions", "status", "--endpoint", endpoint, "--json"); code != exitOK || !strings.Contains(out, `"definition_store":"file"`) {
		t.Errorf("definitions status --json: %d %s", code, out)
	}
	for _, c := range [][2]string{{"definitions", definitionsUsage}, {"definitions nope", definitionsUsage},
		{"definitions status -nope", definitionsStatusUsage}, {"definitions status more", definitionsStatusUsage}} {
		code, _, errOut := run(strings.Fields(c[0])...)
		if code != exitUsage || !strings.Contains(errOut, "For details: praxium definitions") || !strings.Contains(errOut, c[1]) {
			t.Errorf("%s: %d %s", c[0], code, errOut)
		}
	}
	if code, out, _ := run("definitions", "status", "--help"); code != exitOK || !strings.Contains(out, "--endpoint") || !strings.Contains(out, "follow_pending") {
		t.Errorf("the help of definitions status: %d %s", code, out)
	}
	if code, out, _ := run("definitions", "--help"); code != exitOK || !strings.Contains(out, "status    what a running server holds") {
		t.Errorf("the help of definitions: %d %s", code, out)
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	if code, _, errOut := run("definitions", "status", "--endpoint", closed.URL); code == exitOK || !strings.Contains(errOut, "cannot reach the server") {
		t.Errorf("a server that cannot be reached: %d %s", code, errOut)
	}
	if code, _, errOut := run("definitions", "status", "--config", filepath.Join(t.TempDir(), "none.json")); code == exitOK || errOut == "" {
		t.Errorf("a configuration that cannot be read: %d %s", code, errOut)
	}
	answers.mu.Lock()
	answers.status = `"not an answer of the definitions"`
	answers.mu.Unlock()
	if code, _, errOut := run("definitions", "status", "--endpoint", endpoint); code == exitOK || !strings.Contains(errOut, "the answer of the server is not what this program reads") {
		t.Errorf("an answer this program does not read: %d %s", code, errOut)
	}

	dir, _ := appliedFolder(t, d)
	answers.mu.Lock()
	answers.status, answers.asked = rldHeldAnswer, nil
	answers.mu.Unlock()
	code, out, errOut = run("model", "apply", "-file", writeModelFile(t, rldOrgModel("org.rld_cli")), "-data-dir", dir, "-endpoint", endpoint, "-token", fakeToken, "-json")
	if code != exitFailure || !strings.HasPrefix(strings.TrimSpace(out), "{") || strings.Contains(out, "the server holds") || !strings.Contains(errOut, "the definitions are stored, and the server keeps D-12") {
		t.Fatalf("apply with -endpoint whose server keeps another set: %d\n%s%s", code, out, errOut)
	}
	answers.mu.Lock()
	asked := answers.asked
	answers.mu.Unlock()
	if len(asked) != 1 || !strings.HasPrefix(asked[0], "POST /v1/definitions:reload key=cli-") || !strings.HasSuffix(asked[0], "auth=Bearer "+fakeToken) {
		t.Errorf("the server was asked %v", asked)
	}
	code, out, errOut = run("model", "apply", "-file", writeModelFile(t, rldOrgModel("org.rld_cli", "org.rld_cli_2")), "-data-dir", dir, "-endpoint", closed.URL)
	if code != exitFailure || !strings.Contains(out, "stored D-3") || !strings.Contains(errOut, "could not be asked to follow them") {
		t.Errorf("apply with -endpoint whose server cannot be reached: %d\n%s%s", code, out, errOut)
	}
}

// [REQ-796]
// A mark that cannot be read (a folder that is gone or cannot be read) is no mark: every following reads the head, so a change is not
// missed. A following that the server cuts short as it goes down is not said as a failure.
func TestRldAMarkThatCannotBeReadReadsTheHeadAndAStopIsNoFailure(t *testing.T) {
	head := &rldHead{}
	head.rldSet("unused", hldBundle(t, 1), nil)
	f := rldFollowing(head)
	f.mark = headMarkOf(filepath.Join(t.TempDir(), "gone"))
	if _, err := f.mark(context.Background()); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("the mark of a folder that is gone: %v", err)
	}
	for i := 1; i <= 2; i++ {
		if _, err := f.follow(context.Background(), false); err != nil || head.rldReads() != i {
			t.Fatalf("following %d without a mark: %v, %d reads", i, err, head.rldReads())
		}
	}

	logs, logged := logFile(t)
	ticks := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { pollDefinitions(ctx, f, ticks, slog.New(slog.NewTextHandler(logs, nil))); close(done) }()
	head.rldSet("unused", nil, &heldError{dir: "data", cause: errors.New("the file is damaged")})
	inRead, letRead := head.rldHoldReading()
	ticks <- time.Unix(0, 0)
	<-inRead
	cancel()
	close(letRead)
	<-done
	if text := logged(); strings.Contains(text, "keeps the definitions it holds") || f.state().failure == nil {
		t.Errorf("a following cut short by the stop was said as a failure:\n%s", text)
	}
}

// [REQ-796] [REQ-797]
// A server that reads no data folder has nothing to follow: a reload reads no head and says so, with the set it holds. A head that is not
// held because a KG could not be brought to it is said with its own code. A period of less than nothing is refused.
func TestRldAServerWithoutAFolderHasNothingToFollow(t *testing.T) {
	head := &rldHead{}
	head.rldSet("no folder", hldBundle(t, 0), nil)
	f := rldFollowing(head)
	if _, err := f.follow(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	desk := definitionsDesk{f: f, h: f.h}
	st, err := desk.Reload(context.Background())
	if err != nil || st.Store != "none" || st.Held.No != 0 || head.rldReads() != 1 || st.Failure != nil || len(st.KGs) != 0 {
		t.Fatalf("a reload of a server without a folder: %+v %v, %d reads", st, err, head.rldReads())
	}
	if got := failureOf(kernel.Wrap(kernel.CodeConflict, errors.Join(errKGsNotAdded, errors.New("x")), "kept")); got.Code != "kgs_not_added" ||
		!strings.Contains(got.Message, "definitions-status") {
		t.Errorf("the failure of KGs that were not added: %+v", got)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	busy := definitionsDesk{f: f, h: f.h, folder: true}
	head.rldSet("moved", hldBundle(t, 1), nil)
	inRead, letRead := head.rldHoldReading()
	go func() { _, _ = f.follow(context.Background(), false) }()
	<-inRead
	if _, err := busy.Reload(cancelled); !errors.Is(err, context.Canceled) {
		t.Errorf("a reload whose caller went away: %v", err)
	}
	close(letRead)
	var out, errOut bytes.Buffer
	if code := execute([]string{"api", "serve", "-definitions-poll", "-1s"}, &out, &errOut, modelWiring(t)); code != exitFailure ||
		!strings.Contains(errOut.String(), "-definitions-poll wants a duration of 0 or more") {
		t.Errorf("a period below nothing: %d %s", code, errOut.String())
	}
	if ticks, stop := systemWiring().ticks(time.Hour); ticks == nil {
		t.Error("the ticks of the system")
	} else {
		stop()
	}
}
