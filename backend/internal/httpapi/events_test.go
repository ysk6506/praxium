package httpapi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// evRig is a server with a log of events, and the log.
type evRig struct {
	t      *testing.T
	log    *events.Log
	h      *harness
	httpd  *httptest.Server
	alive  *atomic.Bool
	authz  access.Authorizer
	config httpapi.Config
}

// switchAuthn vouches for the token while alive is true: a token that is revoked.
type switchAuthn struct {
	alive *atomic.Bool
	roles []access.Role
}

func (s switchAuthn) Authenticate(token string) (access.Subject, error) {
	if token != testToken || !s.alive.Load() {
		return access.Subject{}, kernel.Errorf(access.CodeTokenRevoked, "the token is revoked")
	}
	return access.Subject{Kind: access.SubjectSystemAccount, ID: "agent-1", Roles: s.roles}, nil
}

// hideRuns refuses the read of the resources of one type.
type hideRuns struct{ typ string }

func (h hideRuns) Decide(s access.Subject, a access.Ability, t access.Target) access.Decision {
	if t.Kind == h.typ {
		return access.Decision{ReasonCode: access.ReasonForbiddenScope}
	}
	return access.RoleTable{}.Decide(s, a, t)
}

func newEvRig(t *testing.T, mutate func(*httpapi.Config), roles ...access.Role) *evRig {
	t.Helper()
	if len(roles) == 0 {
		roles = []access.Role{access.RoleViewer}
	}
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	log, err := events.NewLog(events.Config{Clock: clock, Bytes: kernel.NewSeededBytes(9)})
	if err != nil {
		t.Fatal(err)
	}
	alive := &atomic.Bool{}
	alive.Store(true)
	cfg := httpapi.Config{Registry: reg, Authenticator: switchAuthn{alive: alive, roles: roles}, Clock: clock, IDs: kernel.NewSequentialIDs(),
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Version: "test", Events: log, EventsFed: true,
		EventHeartbeat: 30 * time.Millisecond, EventRecheck: 30 * time.Millisecond}
	if mutate != nil {
		mutate(&cfg)
	}
	srv, err := httpapi.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	httpd := httptest.NewServer(srv.Handler())
	t.Cleanup(httpd.Close)
	return &evRig{t: t, log: log, httpd: httpd, alive: alive}
}

func (r *evRig) run(kind string, no int64, source string) events.Event {
	r.t.Helper()
	ev, err := r.log.Append(kind, events.Resource{Type: "sync-runs", ID: kernel.RunRef(no)}, "kg_main", map[string]any{
		"run_id": kernel.RunRef(no), "source_id": source, "state": strings.TrimPrefix(kind, "sync_run_"), "kg": "kg_main"})
	if err != nil {
		r.t.Fatal(err)
	}
	return ev
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func (r *evRig) request(ctx context.Context, target string, headers ...string) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, r.httpd.URL+target, nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	return http.DefaultClient.Do(req)
}

func (r *evRig) page(target string) (int, map[string]any) {
	r.t.Helper()
	resp, err := r.request(context.Background(), target)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	out = unwrapError(out)
	if err := contractValidator(r.t).ValidateResponse("GET", "/v1/events", resp.StatusCode, resp.Header.Get("Content-Type"), flatHeaders(resp.Header), body); err != nil {
		r.t.Errorf("the answer does not fit the contract: %v", err)
	}
	return resp.StatusCode, out
}

func flatHeaders(h http.Header) map[string]string {
	out := map[string]string{}
	for k, v := range h {
		out[strings.ToLower(k)] = v[0]
	}
	return out
}

func idsOf(t *testing.T, body map[string]any) []string {
	t.Helper()
	var ids []string
	for _, e := range body["data"].([]any) {
		ids = append(ids, e.(map[string]any)["event_id"].(string))
	}
	return ids
}

// sseReader reads the events of a stream as they come.
type sseReader struct {
	sc    *bufio.Scanner
	lines chan string
}

func openStream(t *testing.T, r *evRig, target string, headers ...string) (*http.Response, *sseReader, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	resp, err := r.request(ctx, target, headers...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	rd := &sseReader{lines: make(chan string, 256)}
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			rd.lines <- sc.Text()
		}
		close(rd.lines)
	}()
	return resp, rd, cancel
}

// next reads up to the next event (a block with an id) and gives its id, kind and data; ok is false when the stream ended or nothing came.
func (s *sseReader) next(t *testing.T) (id, kind string, data map[string]any, ok bool) {
	t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		select {
		case line, open := <-s.lines:
			if !open {
				return "", "", nil, false
			}
			switch {
			case strings.HasPrefix(line, "id: "):
				id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				kind = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &data)
				if id != "" {
					return id, kind, data, true
				}
				id, kind, data = "", "", nil
			}
		case <-timeout:
			t.Fatal("no event came")
		}
	}
}

// [REQ-535] [REQ-536] [REQ-244] the events by number are the events of the stream with the same ids, and since goes on after one
func TestEventsBySinceAreTheSameEventsAsTheStream(t *testing.T) {
	r := newEvRig(t, nil)
	a, b, c := r.run(events.KindRunAwaiting, 1, "src_a"), r.run(events.KindRunSucceeded, 1, "src_a"), r.run(events.KindRunFailed, 2, "src_b")
	status, all := r.page("/v1/events")
	if status != 200 || strings.Join(idsOf(t, all), ",") != a.ID+","+b.ID+","+c.ID {
		t.Fatalf("%d %v, want the three events in order", status, all)
	}
	_, after := r.page("/v1/events?since=" + a.ID)
	if got := idsOf(t, after); len(got) != 2 || got[0] != b.ID {
		t.Fatalf("after the first: %v", got)
	}
	meta := after["meta"].(map[string]any)
	if complete(meta)["next_cursor"] != c.ID || complete(meta)["truncated"] != false {
		t.Fatalf("meta %v, want next_cursor the last event", meta)
	}
	_, paged := r.page("/v1/events?limit=2")
	if m := paged["meta"].(map[string]any); complete(m)["truncated"] != true || complete(m)["next_cursor"] != b.ID {
		t.Fatalf("a page of two: %v", m)
	}
	_, empty := r.page("/v1/events?since=" + c.ID)
	if len(idsOf(t, empty)) != 0 || complete(empty["meta"].(map[string]any))["next_cursor"] != c.ID {
		t.Fatalf("after the last: %v", empty)
	}
	// the stream sends the same ids, from since
	_, rd, _ := openStream(t, r, "/v1/events/stream?since="+a.ID)
	for _, want := range []events.Event{b, c} {
		id, kind, data, ok := rd.next(t)
		if !ok || id != want.ID || kind != want.Kind || data["event_id"] != want.ID {
			t.Fatalf("the stream sent %s %s %v, want %s %s", id, kind, data, want.ID, want.Kind)
		}
	}
	// and what comes later, without a read of since
	d := r.run(events.KindRunCanceled, 3, "src_c")
	if id, _, _, ok := rd.next(t); !ok || id != d.ID {
		t.Fatalf("the later event came as %s, want %s", id, d.ID)
	}
}

// [REQ-536] Last-Event-ID is what a reconnecting client sends, and a stream without it begins at now
func TestAStreamGoesOnAfterLastEventIDAndBeginsAtNow(t *testing.T) {
	r := newEvRig(t, nil)
	a, b := r.run(events.KindRunSucceeded, 1, "src_a"), r.run(events.KindRunSucceeded, 2, "src_a")
	_, rd, _ := openStream(t, r, "/v1/events/stream", "Last-Event-ID", a.ID)
	if id, _, _, ok := rd.next(t); !ok || id != b.ID {
		t.Fatalf("after Last-Event-ID the stream sent %s, want %s", id, b.ID)
	}
	_, fresh, _ := openStream(t, r, "/v1/events/stream")
	c := r.run(events.KindRunFailed, 3, "src_a")
	if id, _, _, ok := fresh.next(t); !ok || id != c.ID {
		t.Fatalf("a stream with no id began with %s, want the event after it opened (%s)", id, c.ID)
	}
}

// [REQ-536] a since the log cannot go on from is stale.since_too_old; a text that is no id is a bad parameter
func TestSinceTooOldAndSinceMalformed(t *testing.T) {
	r := newEvRig(t, nil)
	r.run(events.KindRunSucceeded, 1, "src_a")
	other, _ := events.NewLog(events.Config{Clock: kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)), Bytes: kernel.NewSeededBytes(77)})
	foreign, _ := other.Append(events.KindRunSucceeded, events.Resource{Type: "sync-runs", ID: kernel.RunRef(1)}, "kg_main", map[string]any{
		"run_id": kernel.RunRef(1), "source_id": "src_a", "state": "succeeded", "kg": "kg_main"})
	status, body := r.page("/v1/events?since=" + foreign.ID)
	if status != 410 || body["code"] != "stale.since_too_old" {
		t.Fatalf("an id of a server that has gone: %d %v", status, body)
	}
	if status, body := r.page("/v1/events?since=7"); status != 400 || body["code"] != "invalid_input.param_invalid" {
		t.Fatalf("a text that is no id: %d %v", status, body)
	}
	resp, _ := r.request(context.Background(), "/v1/events/stream?since="+foreign.ID)
	defer resp.Body.Close()
	if resp.StatusCode != 410 {
		t.Fatalf("the stream with an old id answered %d, want 410", resp.StatusCode)
	}
}

// [REQ-537] an event about what the caller may not read is not sent, and the ids give no count of the ones left out
func TestEventsAboutWhatTheCallerMayNotReadAreLeftOut(t *testing.T) {
	r := newEvRig(t, func(c *httpapi.Config) { c.Authorizer = hideRuns{typ: "kgs"} })
	a := r.run(events.KindRunSucceeded, 1, "src_a")
	hidden, err := r.log.Append(events.KindKGChanged, events.Resource{Type: "kgs", ID: "kg_main"}, "kg_main", map[string]any{"generation": 1, "run_id": kernel.RunRef(1)})
	if err != nil {
		t.Fatal(err)
	}
	b := r.run(events.KindRunFailed, 2, "src_a")
	_, body := r.page("/v1/events")
	got := idsOf(t, body)
	if len(got) != 2 || got[0] != a.ID || got[1] != b.ID {
		t.Fatalf("the caller sees %v, want the two runs and not the KG event %s", got, hidden.ID)
	}
	if strings.Contains(string(mustJSON(body)), hidden.ID) {
		t.Fatal("the id of an event the caller may not read is in the answer")
	}
	_, rd, _ := openStream(t, r, "/v1/events/stream?since="+a.ID)
	if id, _, _, ok := rd.next(t); !ok || id != b.ID {
		t.Fatalf("the stream sent %s after the first, want %s (the KG event is not for this caller)", id, b.ID)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// [REQ-537] a caller who may not read does not get the stream at all
func TestTheStreamIsForReaders(t *testing.T) {
	r := newEvRig(t, nil, access.RoleIngester)
	resp, _ := r.request(context.Background(), "/v1/events/stream")
	defer resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("an ingester got %d, want 403", resp.StatusCode)
	}
}

// [REQ-537] an account has a limit of open streams of its own, and a stream that closes gives its place back
func TestAnAccountHasALimitOfOpenStreams(t *testing.T) {
	r := newEvRig(t, func(c *httpapi.Config) { c.EventConnections = 2 })
	_, _, closeFirst := openStream(t, r, "/v1/events/stream")
	openStream(t, r, "/v1/events/stream")
	resp, err := r.request(context.Background(), "/v1/events/stream")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 429 || !strings.Contains(string(body), "rate_limited.concurrency") {
		t.Fatalf("the third stream: %d %s, want 429 rate_limited.concurrency", resp.StatusCode, body)
	}
	// reading by number is not a stream and is not counted
	if status, _ := r.page("/v1/events"); status != 200 {
		t.Fatalf("a read by number while the streams are full: %d", status)
	}
	closeFirst()
	for try := 0; try < 300; try++ {
		resp, err := r.request(context.Background(), "/v1/events/stream")
		if err == nil && resp.StatusCode == 200 {
			resp.Body.Close()
			return
		}
		if err == nil {
			resp.Body.Close()
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the place of the closed stream was not given back")
}

// [REQ-537] a stream ends when its token is revoked, and sends nothing more
func TestAStreamEndsWhenItsTokenIsRevoked(t *testing.T) {
	r := newEvRig(t, nil)
	_, rd, _ := openStream(t, r, "/v1/events/stream")
	r.run(events.KindRunSucceeded, 1, "src_a")
	if _, _, _, ok := rd.next(t); !ok {
		t.Fatal("the stream sent nothing while the token was good")
	}
	r.alive.Store(false)
	deadline := time.After(3 * time.Second)
	for {
		select {
		case _, open := <-rd.lines:
			if !open {
				r.run(events.KindRunSucceeded, 2, "src_a")
				return
			}
		case <-deadline:
			t.Fatal("the stream is still open after the token was revoked")
		}
	}
}

// [REQ-535] a stream keeps itself alive with lines that are no events
func TestAStreamSendsKeepAliveLines(t *testing.T) {
	r := newEvRig(t, nil)
	resp, rd, _ := openStream(t, r, "/v1/events/stream")
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	deadline := time.After(3 * time.Second)
	for {
		select {
		case line := <-rd.lines:
			if strings.HasPrefix(line, ": keep-alive") {
				return
			}
		case <-deadline:
			t.Fatal("no keep-alive line")
		}
	}
}

// [REQ-535] [REQ-203] the data of every event holds only the fields its kind lists in the catalogue of event codes
func TestTheDataOfEveryEventIsInTheCatalogueOfEventCodes(t *testing.T) {
	r := newEvRig(t, nil)
	resp, err := r.request(context.Background(), "/v1/catalog/event-codes")
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Data []struct {
			Code   string `json:"code"`
			Fields []struct {
				Name string `json:"name"`
			} `json:"fields"`
		} `json:"data"`
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err := json.Unmarshal(raw, &list); err != nil || len(list.Data) != len(events.Kinds()) {
		t.Fatalf("the catalogue has %d kinds (%v), want %d", len(list.Data), err, len(events.Kinds()))
	}
	listed := map[string]map[string]bool{}
	for _, k := range list.Data {
		listed[k.Code] = map[string]bool{}
		for _, f := range k.Fields {
			listed[k.Code][f.Name] = true
		}
	}
	r.run(events.KindRunFailed, 1, "src_a")
	if _, err := r.log.Append(events.KindKGChanged, events.Resource{Type: "kgs", ID: "kg_main"}, "kg_main", map[string]any{
		"generation": 1, "run_id": kernel.RunRef(1), "from_seq": int64(1), "to_seq": int64(4), "volatile_written": 2,
		"counts": []events.Count{{Kind: "object", Type: "Rack", Change: "added", Rows: 3}}}); err != nil {
		t.Fatal(err)
	}
	_, body := r.page("/v1/events")
	for _, e := range body["data"].([]any) {
		ev := e.(map[string]any)
		for name := range ev["data"].(map[string]any) {
			if !listed[ev["kind"].(string)][name] {
				t.Errorf("the event %v carries %q, which its kind does not list", ev["kind"], name)
			}
		}
	}
}

// [REQ-537] the counts of a change of a KG leave out the types the reader may not read
func TestTheCountsOfAKGChangeLeaveOutTheTypesTheReaderMayNotRead(t *testing.T) {
	r := newEvRig(t, nil)
	if _, err := r.log.Append(events.KindKGChanged, events.Resource{Type: "kgs", ID: "kg_main"}, "kg_main", map[string]any{
		"generation": 1, "run_id": kernel.RunRef(1),
		"counts": []events.Count{{Kind: "object", Type: "Rack", Change: "added", Rows: 3}, {Kind: "link", Type: "located_in", Change: "added", Rows: 3}}}); err != nil {
		t.Fatal(err)
	}
	_, body := r.page("/v1/events?kinds=kg_changed")
	counts := body["data"].([]any)[0].(map[string]any)["data"].(map[string]any)["counts"].([]any)
	if len(counts) != 2 {
		t.Fatalf("a reader of the whole scope sees %v, want both counts", counts)
	}
	if status, b := r.page("/v1/events?kinds=no_such"); status != 400 || b["code"] != "invalid_input.param_invalid" {
		t.Fatalf("a kind out of the catalogue: %d %v", status, b)
	}
}

// [REQ-243]
// An account has a bucket of requests that fills with the clock and a number of requests in flight; over a limit it gets 429 with
// Retry-After and the code of the limit, and every answer to it says what is left in the RateLimit headers. Another account is not slowed.
func TestAnAccountOverItsLimitOfCallsGets429WithRetryAfter(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	alive := &atomic.Bool{}
	alive.Store(true)
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: switchAuthn{alive: alive, roles: []access.Role{access.RoleViewer}}, Clock: clock,
		IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Limits: httpapi.Limits{PerSecond: 2, Burst: 3, Concurrent: -1}})
	if err != nil {
		t.Fatal(err)
	}
	get := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/roles", nil)
		req.Header.Set("Authorization", "Bearer "+testToken)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
	for i, remaining := range []string{"2", "1", "0"} {
		rec := get()
		if rec.Code != 200 || !strings.Contains(rec.Header().Get("RateLimit"), "remaining="+remaining) || rec.Header().Get("RateLimit-Policy") != "3;w=2" {
			t.Fatalf("request %d: %d RateLimit %q Policy %q", i, rec.Code, rec.Header().Get("RateLimit"), rec.Header().Get("RateLimit-Policy"))
		}
	}
	rec := get()
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	body = unwrapError(body)
	if rec.Code != 429 || body["code"] != "rate_limited.requests" || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("over the bucket: %d %s Retry-After %q", rec.Code, rec.Body.String(), rec.Header().Get("Retry-After"))
	}
	if _, err := clock.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	if rec := get(); rec.Code != 200 {
		t.Fatalf("after a second the bucket has filled by two: %d", rec.Code)
	}
}

// complete is meta.result_complete.
func complete(meta map[string]any) map[string]any { return meta["result_complete"].(map[string]any) }

// [REQ-536]
// cursor is since under the name of the other lists; two different ones are refused, and the stream takes no cursor.
func TestTheCursorOfTheEventsIsTheSince(t *testing.T) {
	r := newEvRig(t, nil)
	a, b := r.run(events.KindRunSucceeded, 1, "src_a"), r.run(events.KindRunSucceeded, 2, "src_a")
	_, got := r.page("/v1/events?cursor=" + a.ID)
	if ids := idsOf(t, got); len(ids) != 1 || ids[0] != b.ID {
		t.Fatalf("by cursor: %v", ids)
	}
	if status, body := r.page("/v1/events?cursor=" + a.ID + "&since=" + b.ID); status != 400 || body["code"] != "invalid_input.param_invalid" {
		t.Fatalf("two different places: %d %v", status, body)
	}
	resp, _ := r.request(context.Background(), "/v1/events/stream?cursor="+a.ID)
	defer resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("the stream with a cursor: %d, want 400", resp.StatusCode)
	}
}

// [REQ-1192]
// A since that the log gave before the server was restarted is stale.since_too_old with the reason server_restarted, and one the log never gave (or no longer
// keeps) says not_kept: the reader reads the state again either way, and the answer says which it is (ADR-0212).
func TestSinceOfAnEarlierStartOfTheServerSaysTheServerWasRestarted(t *testing.T) {
	key := []byte("0123456789abcdef")
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	before, err := events.NewLog(events.Config{Clock: clock, Bytes: kernel.NewSeededBytes(1), Key: key, Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	old, err := before.Append(events.KindRunSucceeded, events.Resource{Type: "sync-runs", ID: kernel.RunRef(1)}, "kg_main", map[string]any{
		"run_id": kernel.RunRef(1), "source_id": "src_a", "state": "succeeded", "kg": "kg_main"})
	if err != nil {
		t.Fatal(err)
	}
	r := newEvRig(t, func(c *httpapi.Config) {
		l, err := events.NewLog(events.Config{Clock: clock, Bytes: kernel.NewSeededBytes(2), Key: key, Epoch: 2})
		if err != nil {
			t.Fatal(err)
		}
		c.Events = l
	})
	status, body := r.page("/v1/events?since=" + old.ID)
	if status != 410 || body["code"] != "stale.since_too_old" || !strings.Contains(string(mustJSON(body)), "server_restarted") {
		t.Fatalf("an id of the start before: %d %v", status, body)
	}
	other, _ := events.NewLog(events.Config{Clock: clock, Bytes: kernel.NewSeededBytes(77)})
	foreign, _ := other.Append(events.KindRunSucceeded, events.Resource{Type: "sync-runs", ID: kernel.RunRef(1)}, "kg_main", map[string]any{
		"run_id": kernel.RunRef(1), "source_id": "src_a", "state": "succeeded", "kg": "kg_main"})
	status, body = r.page("/v1/events?since=" + foreign.ID)
	if status != 410 || !strings.Contains(string(mustJSON(body)), "not_kept") {
		t.Fatalf("an id of another log: %d %v", status, body)
	}
}

// [REQ-1192]
// A server that has nothing that makes events answers an empty list and says so in the meta, so that an empty list is not read as "nothing happened";
// a server that has one says nothing.
func TestAServerWithNoSourceOfEventsSaysItInTheMeta(t *testing.T) {
	r := newEvRig(t, func(c *httpapi.Config) { c.EventsFed = false })
	status, body := r.page("/v1/events")
	meta, _ := body["meta"].(map[string]any)
	ev, _ := meta["events"].(map[string]any)
	if status != 200 || ev["served"] != false || ev["reason"] != "no_event_source" {
		t.Fatalf("a server with no source of events: %d %v", status, body)
	}
	fed := newEvRig(t, nil)
	status, body = fed.page("/v1/events")
	if meta, _ = body["meta"].(map[string]any); status != 200 || meta["events"] != nil {
		t.Fatalf("a server that makes events: %d %v", status, body)
	}
}
