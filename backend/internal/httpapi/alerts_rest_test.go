package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The routes of the alerts (ADR-0216, REQ-184, REQ-548, REQ-1243) over the health of obsWorld: the issues the health made, what a caller sees of them, the
// actions of the operator and the heartbeat. What the engine makes of the transitions is tested in the alert unit; here the routes, the roles, the audit
// lines and the shapes against the contract.

type nameRoutes []string

func (r nameRoutes) Has(name string) bool {
	for _, n := range r {
		if n == name {
			return true
		}
	}
	return false
}
func (r nameRoutes) Names() []string { return r }

// alertWorld is a server whose observability holds the failing source src_servers (and, with rackData, the racks' dataset that has no data), over which the
// alerts have made their issues.
func alertWorld(t *testing.T, opts kgOptions, rackData bool, roles ...access.Role) *kgWorld {
	t.Helper()
	opts.alerts = func(obs *observe.Service, clock kernel.Clock) *alert.Service {
		svc := alert.New(alert.Config{Store: alert.NewMem(), Health: obs.Store(), Routes: nameRoutes{"default"}, Clock: clock, BeatEvery: time.Minute})
		if _, err := svc.Step(context.Background()); err != nil {
			t.Fatal(err)
		}
		return svc
	}
	return obsWorldWith(t, opts, rackData, roles...)
}

// idemKeys makes a new Idempotency-Key for every call of a test.
type idemKeys int

func (k *idemKeys) next() []string {
	*k++
	return []string{"Idempotency-Key", fmt.Sprintf("alert-test-key-%04d", *k)}
}

func firstAlert(t *testing.T, w *kgWorld, root string) map[string]any {
	t.Helper()
	for _, x := range okJSON(t, w.get("/v1/alerts"))["data"].([]any) {
		if m := x.(map[string]any); m["root_id"] == root {
			return m
		}
	}
	t.Fatalf("no alert about %s", root)
	return nil
}

// [REQ-184] [REQ-548] [REQ-1302] a failing source is one alert for everything under it, named by its issue_id and its recurrence, and the routes fit the contract.
func TestAlertsOfAKGAreOneIssueForOneRootCause(t *testing.T) {
	w := alertWorld(t, kgOptions{}, false)
	validator := contractValidator(t)
	r := w.get("/v1/alerts?kg=main")
	if err := validator.ValidateResponse("GET", "/v1/alerts", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatal(err)
	}
	body := okJSON(t, r)
	rows := body["data"].([]any)
	if len(rows) != 1 {
		t.Fatalf("one root cause is one alert: %s", r.body)
	}
	a := rows[0].(map[string]any)
	if a["root_kind"] != "source" || a["root_id"] != "src_servers" || a["state"] != "open" || a["recurrence"] != float64(1) || a["severity"] != "critical" || a["rule_id"] != "default-run-failed" {
		t.Errorf("the alert: %+v", a)
	}
	if members := a["members"].([]any); len(members) != 4 {
		t.Errorf("the source and the three under it: %+v", a["members"])
	}
	if meta := body["meta"].(map[string]any); meta["some_hidden"] != false || meta["hidden_count"] != float64(0) {
		t.Errorf("meta: %+v", meta)
	}
	one := w.get("/v1/alerts/" + a["issue_id"].(string))
	if err := validator.ValidateResponse("GET", "/v1/alerts/{alert_id}", one.status, one.header.Get("Content-Type"), one.headers, one.body); err != nil {
		t.Fatal(err)
	}
	d := okJSON(t, one)["data"].(map[string]any)
	if occ := d["occurrences"].([]any); len(occ) != 1 || occ[0].(map[string]any)["recurrence"] != float64(1) {
		t.Errorf("the occurrences: %+v", d["occurrences"])
	}
	if nf := w.get("/v1/alerts/iss_0000000000000000"); nf.status != 404 || nf.code(t) != "not_found.resource" {
		t.Errorf("no such alert: %d %s", nf.status, nf.body)
	}
	// REQ-1302: the list is tagged by its body and a request that holds the tag gets 304
	if tag := r.header.Get("ETag"); tag == "" {
		t.Error("the list of alerts has no tag")
	} else if again := w.send(sample{method: http.MethodGet, target: "/v1/alerts?kg=main"}, true, "If-None-Match", tag); again.status != http.StatusNotModified {
		t.Errorf("the same tag: %d", again.status)
	}
	if bad := w.get("/v1/alerts?filter[colour][equals]=red"); bad.status != 400 {
		t.Errorf("an unknown filter: %d", bad.status)
	}
	if none := w.get("/v1/alerts?kg=no-such-kg"); none.status != 404 {
		t.Errorf("an unknown KG: %d %s", none.status, none.body)
	}
	if w.get("/v1/alerts?filter[state][equals]=resolved").status != 200 {
		t.Error("the filter on the state")
	}
}

// [REQ-184] [REQ-1242] the rules in force are the ones the product brings, and the heartbeat says whether the way alerts go is well.
func TestAlertRulesAndHeartbeat(t *testing.T) {
	w := alertWorld(t, kgOptions{}, false)
	validator := contractValidator(t)
	r := w.get("/v1/alert-rules")
	if err := validator.ValidateResponse("GET", "/v1/alert-rules", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, x := range okJSON(t, r)["data"].([]any) {
		ids = append(ids, x.(map[string]any)["rule_id"].(string))
	}
	if strings.Join(ids, ",") != "default-expectation,default-health,default-no-data,default-objective,default-run-failed" {
		t.Errorf("the rules: %v", ids)
	}
	// REQ-1242.
	hb := w.get("/v1/alert-heartbeat")
	if err := validator.ValidateResponse("GET", "/v1/alert-heartbeat", hb.status, hb.header.Get("Content-Type"), hb.headers, hb.body); err != nil {
		t.Fatal(err)
	}
	d := okJSON(t, hb)["data"].(map[string]any)
	if d["status"] != "ok" || d["every_seconds"] != float64(60) || len(d["routes"].([]any)) != 1 || d["worked_at"] == nil {
		t.Errorf("the heartbeat: %+v", d)
	}
}

// [REQ-1243] an operator takes an alert and holds it back and lets it go; each change is in the audit record, a repeat changes nothing, and a viewer may not.
func TestAnOperatorTakesAndSilencesAnAlert(t *testing.T) {
	audit := access.NewMemoryAuditLog(0, nil)
	w := alertWorld(t, kgOptions{audit: audit}, false, access.RoleViewer, access.RoleOperator)
	validator := contractValidator(t)
	var keys idemKeys
	id := firstAlert(t, w, "src_servers")["issue_id"].(string)
	// every change names the tag the issue has now (ADR-0225)
	with := func() []string { return append(keys.next(), "If-Match", w.get("/v1/alerts/"+id).header.Get("ETag")) }

	ack := w.post("/v1/alerts/"+id+":acknowledge", `{}`, with()...)
	if err := validator.ValidateResponse("POST", "/v1/alerts/{alert_id}:acknowledge", ack.status, ack.header.Get("Content-Type"), ack.headers, ack.body); err != nil {
		t.Fatal(err)
	}
	got := okJSON(t, ack)
	if got["data"].(map[string]any)["acknowledged_by"] != "test-user" || got["meta"].(map[string]any)["changed"] != true {
		t.Errorf("acknowledge: %s", ack.body)
	}
	if again := okJSON(t, w.post("/v1/alerts/"+id+":acknowledge", `{}`, with()...)); again["meta"].(map[string]any)["changed"] != false {
		t.Errorf("a second take changes nothing: %+v", again)
	}

	until := time.Date(2030, 1, 2, 5, 4, 5, 0, time.UTC).Format(time.RFC3339)
	sil := w.post("/v1/alerts/"+id+":silence", `{"until":"`+until+`","reason":"the source is being moved"}`, with()...)
	if err := validator.ValidateResponse("POST", "/v1/alerts/{alert_id}:silence", sil.status, sil.header.Get("Content-Type"), sil.headers, sil.body); err != nil {
		t.Fatal(err)
	}
	if okJSON(t, sil)["data"].(map[string]any)["until"] != until {
		t.Errorf("silence: %s", sil.body)
	}
	if a := firstAlert(t, w, "src_servers"); a["silenced_until"] != until || a["state"] != "open" {
		t.Errorf("a silence holds the alert back and does not end it: %+v", a)
	}
	for name, body := range map[string]string{"no time": `{}`, "not a time": `{"until":"tomorrow"}`, "in the past": `{"until":"2030-01-02T03:04:30Z"}`,
		"too far": `{"until":"2031-01-02T03:04:05Z"}`, "a long reason": `{"until":"` + until + `","reason":"` + strings.Repeat("x", 300) + `"}`} {
		if r := w.post("/v1/alerts/"+id+":silence", body, with()...); r.status != 422 {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	un := w.post("/v1/alerts/"+id+":unsilence", `{}`, with()...)
	if err := validator.ValidateResponse("POST", "/v1/alerts/{alert_id}:unsilence", un.status, un.header.Get("Content-Type"), un.headers, un.body); err != nil {
		t.Fatal(err)
	}
	if okJSON(t, un)["meta"].(map[string]any)["changed"] != true || firstAlert(t, w, "src_servers")["silenced_until"] != nil {
		t.Errorf("unsilence: %s", un.body)
	}
	if again := okJSON(t, w.post("/v1/alerts/"+id+":unsilence", `{}`, with()...)); again["meta"].(map[string]any)["changed"] != false {
		t.Errorf("a second unsilence changes nothing: %+v", again)
	}
	if nf := w.post("/v1/alerts/iss_0000000000000000:acknowledge", `{}`, append(keys.next(), "If-Match", `"x"`)...); nf.status != 404 {
		t.Errorf("no such alert: %d", nf.status)
	}
	if noKey := w.post("/v1/alerts/"+id+":acknowledge", `{}`, "Idempotency-Key", ""); noKey.status != 400 {
		t.Errorf("no Idempotency-Key: %d", noKey.status)
	}

	lines, err := audit.Query(context.Background(), access.AuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for i := len(lines) - 1; i >= 0; i-- { // the newest first
		l := lines[i]
		if strings.HasPrefix(l.Action, "alert_") {
			actions = append(actions, l.Action)
			if l.TargetKind != "alert" || l.TargetID != id || l.Actor != "test-user" {
				t.Errorf("the line: %+v", l)
			}
		}
	}
	if strings.Join(actions, ",") != "alert_acknowledged,alert_silenced,alert_silence_ended" {
		t.Errorf("the audit record holds %v: one line for each change and none for a repeat", actions)
	}

	viewer := alertWorld(t, kgOptions{}, false)
	vid := firstAlert(t, viewer, "src_servers")["issue_id"].(string)
	for _, verb := range []string{"acknowledge", "silence", "unsilence"} {
		if r := viewer.post("/v1/alerts/"+vid+":"+verb, `{"until":"`+until+`"}`, keys.next()...); r.status != 403 {
			t.Errorf("a viewer %ss an alert: %d %s", verb, r.status, r.body)
		}
	}
}

// [REQ-1243] [REQ-1300] a caller whose grants cut the rows of a type sees the alerts about what it reads and none about what it does not, is told no number of them,
// and an alert it does not see is not found.
func TestAlertsOfACallerWhoseRowsAreCut(t *testing.T) {
	store := &grStore{clock: kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))}
	w := alertWorld(t, kgOptions{grants: store, scopeKeys: true}, true)
	if rows := okJSON(t, w.get("/v1/alerts"))["data"].([]any); len(rows) != 2 {
		t.Fatalf("a caller that reads it all sees both: %d", len(rows))
	}
	hidden := firstAlert(t, w, "src_servers")["issue_id"].(string)
	store.grants = append(store.grants, cutGrant())
	r := w.get("/v1/alerts")
	body := okJSON(t, r)
	rows := body["data"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["root_id"] != "src_racks/ds_racks" {
		t.Fatalf("the alerts of a cut caller: %s", r.body)
	}
	if _, has := rows[0].(map[string]any)["check"]; has {
		t.Errorf("what is wrong with the records is told to a caller that does not read them: %+v", rows[0])
	}
	meta := body["meta"].(map[string]any)
	if meta["some_hidden"] != true || meta["hidden_count"] != nil {
		t.Errorf("the number of what is hidden is told to a caller whose rows are cut: %+v", meta)
	}
	// REQ-1300: the one shape of what is hidden says the same, and tells no number either
	if h, _ := meta["hidden"].(map[string]any); h["has_hidden"] != true || h["hidden_reached"] != true || h["hidden_reached_count"] != nil {
		t.Errorf("meta.hidden of a caller whose rows are cut: %+v", meta["hidden"])
	}
	if nf := w.get("/v1/alerts/" + hidden); nf.status != 404 || nf.code(t) != "not_found.resource" {
		t.Errorf("an alert of what the caller does not read: %d %s", nf.status, nf.body)
	}
}

// [REQ-184] a server that makes no alerts says so.
func TestWithoutAlertsTheRoutesSayUnavailable(t *testing.T) {
	w := obsWorld(t)
	for _, target := range []string{"/v1/alerts", "/v1/alerts/iss_0123456789abcdef", "/v1/alert-rules", "/v1/alert-heartbeat"} {
		if r := w.get(target); r.status != 503 || r.code(t) != "server.unavailable" {
			t.Errorf("%s: %d %s", target, r.status, r.body)
		}
	}
}

// [REQ-1243] the events of an alert are about the resource the problem began in: a caller that does not read that resource is not sent them, and a caller whose
// rows are cut is told of no alert it may not read.
func TestEventsOfAlertsAreOfTheRootCauseTheCallerSees(t *testing.T) {
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	log, err := events.NewLog(events.Config{Clock: clock, Bytes: kernel.NewSeededBytes(3)})
	if err != nil {
		t.Fatal(err)
	}
	store := &grStore{clock: clock}
	w := alertWorld(t, kgOptions{grants: store, scopeKeys: true, events: log}, true)
	kg := w.kg.ID.String()
	tell := func(kind, root, id string) string {
		ev, err := log.Append(kind, events.Resource{Type: "alerts", ID: id}, kg, map[string]any{"issue_id": id, "recurrence": 1, "kg": kg, "severity": "critical",
			"rule_id": "default-run-failed", "route": "default", "root_kind": map[string]string{"src_servers": "source"}[root] + map[string]string{"src_racks/ds_racks": "dataset"}[root], "root_id": root, "delivery": "none"})
		if err != nil {
			t.Fatal(err)
		}
		return ev.ID
	}
	a := tell(events.KindIssueOpened, "src_servers", "iss_0000000000000001")
	b := tell(events.KindIssueOpened, "src_racks/ds_racks", "iss_0000000000000002")
	ids := func() []string {
		r := w.get("/v1/events")
		var out []string
		for _, e := range okJSON(t, r)["data"].([]any) {
			out = append(out, e.(map[string]any)["event_id"].(string))
		}
		return out
	}
	if got := ids(); len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("a caller that reads it all is sent both: %v", got)
	}
	store.grants = append(store.grants, cutGrant())
	if got := ids(); len(got) != 1 || got[0] != b {
		t.Fatalf("a caller whose rows are cut is sent the alert about what it reads only: %v want %s", got, b)
	}
}

// [REQ-1325] an action on an alert names the tag the alert was read with: none is 428, a tag that is no longer the alert's is 412 with the tag it has now, "*" is any,
// and the answer of a change carries the new tag.
func TestAnActionOnAnAlertNamesTheTagItWasReadWith(t *testing.T) {
	w := alertWorld(t, kgOptions{}, false, access.RoleViewer, access.RoleOperator)
	var keys idemKeys
	id := firstAlert(t, w, "src_servers")["issue_id"].(string)
	until := time.Date(2030, 1, 2, 5, 4, 5, 0, time.UTC).Format(time.RFC3339)
	tagBefore := w.get("/v1/alerts/" + id).header.Get("ETag")
	if r := w.post("/v1/alerts/"+id+":acknowledge", `{}`, keys.next()...); r.status != 428 || !strings.Contains(string(r.body), "invalid_input.precondition_required") {
		t.Errorf("no If-Match: %d %s", r.status, r.body)
	}
	if r := w.post("/v1/alerts/"+id+":silence", `{"until":"`+until+`"}`, append(keys.next(), "If-Match", `"stale"`)...); r.status != 412 || r.header.Get("ETag") != tagBefore ||
		!strings.Contains(string(r.body), tagBefore[1:len(tagBefore)-1]) {
		t.Errorf("a stale tag: %d %v %s", r.status, r.header, r.body)
	}
	if r := w.post("/v1/alerts/"+id+":unsilence", `{}`, append(keys.next(), "If-Match", `"stale"`)...); r.status != 412 {
		t.Errorf("a stale tag on unsilence: %d", r.status)
	}
	held := w.post("/v1/alerts/"+id+":silence", `{"until":"`+until+`"}`, append(keys.next(), "If-Match", "*")...)
	if held.status != 200 || held.header.Get("ETag") == "" || held.header.Get("ETag") == tagBefore {
		t.Errorf("the change gives the new tag: %d %v", held.status, held.header)
	}
	if got := w.get("/v1/alerts/" + id); got.header.Get("ETag") != held.header.Get("ETag") || okJSON(t, got)["data"].(map[string]any)["etag"] != held.header.Get("ETag") {
		t.Errorf("the tag of the answer is the tag of the alert: %s %s", held.header.Get("ETag"), got.header.Get("ETag"))
	}
	if a := firstAlert(t, w, "src_servers"); a["etag"] != held.header.Get("ETag") {
		t.Errorf("a list names the tag too: %+v", a)
	}
}
