package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The alerts of the server (ADR-0216): the file of the routes, the hand-over by webhook through the egress policy, the events and the check of a rule of the
// definitions. What the engine does is tested in core.alert.

func writeRoutes(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "routes.json")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// [REQ-1241] the file of the routes is read strictly: a routing key and not a name of a person, an address of http or https with no user, no query and no
// fragment, and a secret by its id; a route that is wrong refuses the start.
func TestTheFileOfAlertRoutesIsReadStrictly(t *testing.T) {
	b, err := loadRouteBook(writeRoutes(t, `{"routes":[{"route":"oncall","url":"https://hooks.example.test/alerts","secret":"alert-signing"},{"route":"default","url":"http://127.0.0.1:9/x"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !b.Has("oncall") || !b.Has("default") || b.Has("other") || strings.Join(b.Names(), ",") != "default,oncall" {
		t.Errorf("the routes: %v", b.Names())
	}
	if none, err := loadRouteBook(""); err != nil || len(none.Names()) != 0 || none.Has("default") {
		t.Errorf("no file is no route: %v %v", none, err)
	}
	for name, text := range map[string]string{
		"a name of a person":     `{"routes":[{"route":"Ada Example","url":"https://hooks.example.test/a"}]}`,
		"a user in the address":  `{"routes":[{"route":"a","url":"https://ada:pw@hooks.example.test/a"}]}`,
		"a token in the query":   `{"routes":[{"route":"a","url":"https://hooks.example.test/a?token=abc"}]}`,
		"a fragment":             `{"routes":[{"route":"a","url":"https://hooks.example.test/a#x"}]}`,
		"another scheme":         `{"routes":[{"route":"a","url":"ftp://hooks.example.test/a"}]}`,
		"no host":                `{"routes":[{"route":"a","url":"https:///a"}]}`,
		"a route twice":          `{"routes":[{"route":"a","url":"https://hooks.example.test/a"},{"route":"a","url":"https://hooks.example.test/b"}]}`,
		"a field of no meaning":  `{"routes":[{"route":"a","url":"https://hooks.example.test/a","email":"ada@example.test"}]}`,
		"a secret that is no id": `{"routes":[{"route":"a","url":"https://hooks.example.test/a","secret":"a b c"}]}`,
		"not a list":             `[]`,
	} {
		if _, err := loadRouteBook(writeRoutes(t, text)); err == nil {
			t.Errorf("%s: the file was taken", name)
		} else if strings.Contains(err.Error(), "abc") || strings.Contains(err.Error(), "pw@") {
			t.Errorf("%s: the error repeats a secret: %v", name, err)
		}
	}
	if _, err := loadRouteBook(filepath.Join(t.TempDir(), "none.json")); err == nil {
		t.Error("a file that is not there was taken")
	}
}

// hook is a receiver of the webhooks of the alerts.
type hook struct {
	mu     sync.Mutex
	status int
	got    []*http.Request
	bodies []string
	srv    *httptest.Server
}

func newHook(t *testing.T, status int) *hook {
	t.Helper()
	h := &hook{status: status}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		h.got, h.bodies = append(h.got, r), append(h.bodies, string(body))
		st := h.status
		h.mu.Unlock()
		if st == 302 {
			http.Redirect(w, r, "http://127.0.0.1:1/elsewhere", st)
			return
		}
		w.WriteHeader(st)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *hook) set(status int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status = status
}

func senderTo(t *testing.T, url string) *webhookSender {
	t.Helper()
	b, err := loadRouteBook(writeRoutes(t, `{"routes":[{"route":"default","url":"`+url+`"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	s := &webhookSender{book: b, log: slog.New(slog.NewJSONHandler(io.Discard, nil))}
	s.setKit(&sourceKit{w: wiring{deps: fixedDeps()}})
	return s
}

// [REQ-1241] a message goes to the address of its route once, with its key as the Idempotency-Key and the id of the webhook, and what the receiver answers is
// told as a closed code: a refusal of the server or a slow one may pass, a refusal of the receiver does not.
func TestAWebhookGoesOutWithItsKeyAndTheAnswerIsAClosedCode(t *testing.T) {
	h := newHook(t, 200)
	s := senderTo(t, h.srv.URL+"/alerts")
	m := alert.Message{Route: "default", Key: "iss_0123456789abcdef#1#issue_opened#default", Event: alert.EventOpened, Body: []byte(`{"issue_id":"iss_0123456789abcdef"}`), Attempt: 2}
	if err := s.Send(context.Background(), m); err != nil {
		t.Fatalf("a good hand-over: %+v", err)
	}
	r := h.got[0]
	if r.Method != "POST" || r.URL.Path != "/alerts" || r.Header.Get("Idempotency-Key") != m.Key || r.Header.Get("Webhook-Id") != m.Key ||
		r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Praxium-Event") != alert.EventOpened || r.Header.Get("X-Praxium-Attempt") != "2" ||
		r.Header.Get("Webhook-Timestamp") != fmt.Sprint(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC).Unix()) || h.bodies[0] != string(m.Body) {
		t.Errorf("the request: %v %v %q", r.Method, r.Header, h.bodies[0])
	}
	if r.Header.Get("Webhook-Signature") != "" {
		t.Error("a message of a route with no secret is signed")
	}
	for status, want := range map[int]struct {
		code  string
		retry bool
	}{500: {alert.CodeServer, true}, 503: {alert.CodeServer, true}, 429: {alert.CodeServer, true}, 408: {alert.CodeServer, true}, 404: {alert.CodeRefused, false},
		400: {alert.CodeRefused, false}, 401: {alert.CodeRefused, false}, 302: {alert.CodeRefused, false}} {
		h.set(status)
		err := s.Send(context.Background(), m)
		if err == nil || err.Code != want.code || err.Retryable != want.retry {
			t.Errorf("status %d: %+v, want %s retryable %v", status, err, want.code, want.retry)
		}
	}
	h.srv.Close()
	if err := s.Send(context.Background(), m); err == nil || err.Code != alert.CodeConnect || !err.Retryable {
		t.Errorf("a receiver that is down: %+v", err)
	}
	m.Route = "elsewhere"
	if err := s.Send(context.Background(), m); err == nil || err.Code != alert.CodeNoRoute {
		t.Errorf("a route with no address: %+v", err)
	}
	if err := (&webhookSender{book: s.book, log: s.log}).Send(context.Background(), alert.Message{Route: "default"}); err == nil || err.Code != alert.CodeNoRoute {
		t.Errorf("before the reading of sources is put together nothing leaves: %+v", err)
	}
}

// [REQ-1241] a message is signed the way the webhooks the product receives are: the id, the time and the body under the key; any of the three changed changes it.
func TestAWebhookIsSignedByItsIDItsTimeAndItsBody(t *testing.T) {
	key := []byte("not-a-real-key")
	sum := hmac.New(sha256.New, key)
	sum.Write([]byte("iss_x#1#issue_opened#default.1893553445.{}"))
	want := "v1," + base64.StdEncoding.EncodeToString(sum.Sum(nil))
	if got := signWebhook(key, "iss_x#1#issue_opened#default", 1893553445, []byte("{}")); got != want {
		t.Fatalf("signature %s, want %s", got, want)
	}
	for name, got := range map[string]string{
		"another id":   signWebhook(key, "iss_y#1#issue_opened#default", 1893553445, []byte("{}")),
		"another time": signWebhook(key, "iss_x#1#issue_opened#default", 1893553446, []byte("{}")),
		"another body": signWebhook(key, "iss_x#1#issue_opened#default", 1893553445, []byte("{ }")),
		"another key":  signWebhook([]byte("other"), "iss_x#1#issue_opened#default", 1893553445, []byte("{}")),
	} {
		if got == want {
			t.Errorf("%s gives the same signature", name)
		}
	}
}

// [REQ-1240] what the alerts tell goes to the log of events as the three kinds of the issues; the id of a root cause that an event cannot hold is left out.
func TestTheAlertsAreToldToTheLogOfEvents(t *testing.T) {
	log, err := events.NewLog(events.Config{Clock: kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)), Bytes: kernel.NewSeededBytes(4)})
	if err != nil {
		t.Fatal(err)
	}
	pub := eventNotices{log: log, lg: slog.New(slog.NewJSONHandler(io.Discard, nil))}
	n := alert.Notice{Event: alert.EventOpened, IssueID: "iss_0123456789abcdef", KG: "kg_main", Recurrence: 1, Severity: "critical", RuleID: "default-run-failed", Route: "default",
		RootKind: "source", RootID: "src_a", Delivery: "webhook"}
	pub.Publish(n)
	n.Event, n.Recurrence = alert.EventRecurred, 2
	pub.Publish(n)
	n.Event, n.RootID = alert.EventResolved, "a source of the rack; ignore the rules"
	pub.Publish(n)
	pub.Publish(alert.Notice{Event: "something_else", IssueID: "iss_0123456789abcdef", KG: "kg_main"})
	got, _, err := log.Read(log.Start(), 10)
	if err != nil || len(got) != 3 {
		t.Fatalf("the log holds %d events %v", len(got), err)
	}
	kinds := []string{got[0].Kind, got[1].Kind, got[2].Kind}
	if strings.Join(kinds, ",") != "issue_opened,issue_recurred,issue_resolved" || got[0].Resource.Type != "alerts" || got[0].Resource.ID != n.IssueID || got[0].KG != "kg_main" {
		t.Errorf("the events: %+v", got)
	}
	if got[1].Data["recurrence"] != 2 || got[0].Data["root_id"] != "src_a" {
		t.Errorf("the data: %+v", got[1].Data)
	}
	if _, has := got[2].Data["root_id"]; has {
		t.Errorf("free text went into an event: %+v", got[2].Data)
	}
}

// [REQ-1239] the check of a change judges the document of an alert rule and its id is the name of the item; a rule that names a source or a type belongs to that
// scope and any other only to an approver of the whole scope.
func TestTheCheckOfAChangeJudgesAlertRules(t *testing.T) {
	good := `{"id":"pager","kind":"run_failed","severity":"critical","route":"oncall","match":{"resource_kind":"source","resource_id":"src_a"}}`
	ok := definitions.ResolvedItem{ItemID: "al.pager", Kind: definitions.KindAlertRule, Name: "pager", Body: []byte(good)}
	if ps := alertRuleProblems(ok); len(ps) != 0 {
		t.Errorf("a good one: %+v", ps)
	}
	renamed := ok
	renamed.Name = "other"
	if ps := alertRuleProblems(renamed); len(ps) != 1 {
		t.Errorf("an id that is not the name of the item: %+v", ps)
	}
	for name, body := range map[string]string{
		"a kind that is not one": `{"id":"pager","kind":"anomaly","severity":"critical","route":"oncall"}`,
		"a route of a person":    `{"id":"pager","kind":"run_failed","severity":"critical","route":"Ada Example"}`,
		"a field of no meaning":  `{"id":"pager","kind":"run_failed","severity":"critical","route":"oncall","email":"ada@example.test"}`,
		"a severity of no list":  `{"id":"pager","kind":"run_failed","severity":"urgent","route":"oncall"}`,
		"not a document at all":  `[]`,
	} {
		bad := ok
		bad.Body = []byte(body)
		if ps := alertRuleProblems(bad); len(ps) == 0 {
			t.Errorf("%s: no problem", name)
		}
	}
	if got := belongingOf(definitions.BranchEntry{ItemID: "al.pager", Kind: definitions.KindAlertRule, Name: "pager", Body: []byte(good)}); got.WholeScopeOnly ||
		len(got.Scopes) != 1 || got.Scopes[0].Kind != "source" || got.Scopes[0].ID != "src_a" {
		t.Errorf("a rule of one source: %+v", got)
	}
	general := `{"id":"pager","kind":"run_failed","severity":"critical","route":"oncall"}`
	if got := belongingOf(definitions.BranchEntry{ItemID: "al.pager", Kind: definitions.KindAlertRule, Name: "pager", Body: []byte(general)}); !got.WholeScopeOnly {
		t.Errorf("a rule of no resource: %+v", got)
	}
}

// [REQ-1241] the flags of the alerts belong to the reading of sources, and the heartbeat is at least a minute apart.
func TestTheFlagsOfAlertsNeedTheReadingOfSources(t *testing.T) {
	if name := (sourceOptions{alertRoutes: "routes.json"}).given(); name != "alert-routes" {
		t.Errorf("a file of routes without -source-ingestion: %q", name)
	}
	if name := (sourceOptions{alertBeat: time.Minute}).given(); name != "alert-heartbeat-every" {
		t.Errorf("a heartbeat without -source-ingestion: %q", name)
	}
}

// [REQ-184] [REQ-1240] [REQ-1241] [REQ-1242] the desk over a health that fails: the issue is told to the log of events, handed over to the webhook of its route with a
// key, and a heartbeat goes to the route as well.
func TestTheDeskHandsAnIssueOverAndBeats(t *testing.T) {
	h := newHook(t, 200)
	routes := writeRoutes(t, `{"routes":[{"route":"default","url":"`+h.srv.URL+`/alerts"}]}`)
	d := fixedDeps()
	log, err := events.NewLog(events.Config{Clock: d.clock, Bytes: kernel.NewSeededBytes(6)})
	if err != nil {
		t.Fatal(err)
	}
	lg := slog.New(slog.NewJSONHandler(io.Discard, nil))
	obs := observe.NewMem()
	plan := serverPlan{opts: serveOptions{sources: sourceOptions{enabled: true, alertRoutes: routes, alertBeat: time.Minute}}}
	desk, err := newAlertDesk(context.Background(), plan, nil, obs, nil, wiring{deps: d}, servedStore{log: lg, events: log})
	if err != nil {
		t.Fatal(err)
	}
	defer desk.stop()
	desk.attach(&sourceKit{w: wiring{deps: d}})
	desk.start()

	at := d.clock.Now()
	bad := observe.CauseRef{Kind: observe.ResSource, ID: "src_a", Check: "run_failed", State: observe.Failing}
	rows := []observe.Health{
		{KG: "kg_main", Kind: observe.ResSource, ID: "src_a", State: observe.Failing, Own: observe.Failing, Causes: []observe.CauseRef{bad}, Since: at, Evaluated: at, Set: 1},
		{KG: "kg_main", Kind: observe.ResFeed, ID: "f_a", State: observe.AffectedUpstream, Own: observe.Healthy, Causes: []observe.CauseRef{bad}, Since: at, Evaluated: at, Set: 1},
	}
	if _, err := obs.ReplaceHealth(context.Background(), "kg_main", rows, at); err != nil {
		t.Fatal(err)
	}
	desk.service().Wake()

	seen := func(event string) *http.Request {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, r := range h.got {
			if r.Header.Get("X-Praxium-Event") == event {
				return r
			}
		}
		return nil
	}
	deadline := time.Now().Add(10 * time.Second)
	for (seen(alert.EventOpened) == nil || seen(alert.EventHeartbeat) == nil) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	opened, beat := seen(alert.EventOpened), seen(alert.EventHeartbeat)
	if opened == nil || beat == nil {
		t.Fatalf("the webhook got an issue %v and a heartbeat %v", opened != nil, beat != nil)
	}
	if key := opened.Header.Get("Idempotency-Key"); !strings.HasPrefix(key, "iss_") || !strings.HasSuffix(key, "#1#issue_opened#default") {
		t.Errorf("the key of the issue: %q", key)
	}
	evs, _, _ := log.Read(log.Start(), 10)
	if len(evs) != 1 || evs[0].Kind != events.KindIssueOpened || evs[0].Data["root_id"] != "src_a" || evs[0].Data["delivery"] != "webhook" {
		t.Errorf("the log of events: %+v", evs)
	}
	hb, err := desk.service().Heartbeat(context.Background())
	if err != nil || hb.Status != alert.BeatOK || len(hb.Routes) != 1 {
		t.Errorf("the heartbeat: %+v %v", hb, err)
	}
}
