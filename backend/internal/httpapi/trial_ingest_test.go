package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The routes of the trial ingests over a fake of their service (REQ-1513, REQ-1516, REQ-1519). The service over a real server is tested in cmd/praxium
// (trial_pg_test.go). Every name and address is made up.

type trFake struct {
	trials map[int64]httpapi.TrialIngest
	err    error
	in     httpapi.TrialStartInput
	who    httpapi.ItemsWho
	filter httpapi.TrialListFilter
	next   int64
}

func trNewFake() *trFake { return &trFake{trials: map[int64]httpapi.TrialIngest{}} }

var trLimits = httpapi.TrialLimits{MaxRequests: 300, MaxRequestsCap: 2000, MaxRecords: 1000, MaxRecordsCap: 20000, MaxSeconds: 120, MaxSecondsCap: 600, MaxConcurrent: 2}

func (f *trFake) Limits() httpapi.TrialLimits { return trLimits }

func (f *trFake) Start(_ context.Context, in httpapi.TrialStartInput, who httpapi.ItemsWho) (httpapi.TrialIngest, error) {
	f.in, f.who = in, who
	if f.err != nil {
		return httpapi.TrialIngest{}, f.err
	}
	f.next++
	t := trSample(f.next, in.Actor, "receiving")
	f.trials[t.ID] = t
	return t, nil
}

func (f *trFake) Get(_ context.Context, id int64) (httpapi.TrialIngest, error) {
	if t, ok := f.trials[id]; ok {
		return t, nil
	}
	return httpapi.TrialIngest{}, kernel.Errorf(kernel.CodeNotFound, "no trial")
}

func (f *trFake) List(_ context.Context, fl httpapi.TrialListFilter) ([]httpapi.TrialIngest, error) {
	f.filter = fl
	var out []httpapi.TrialIngest
	for id := int64(len(f.trials)); id >= 1; id-- {
		if t := f.trials[id]; fl.CreatedBy == "" || t.CreatedBy == fl.CreatedBy {
			out = append(out, t)
		}
	}
	return out, nil
}

func (f *trFake) Cancel(_ context.Context, id int64) (httpapi.TrialIngest, error) {
	t, ok := f.trials[id]
	if !ok {
		return httpapi.TrialIngest{}, kernel.Errorf(kernel.CodeNotFound, "no trial")
	}
	t.CancelAsked = true
	f.trials[id] = t
	return t, nil
}

func trSample(id int64, by, stage string) httpapi.TrialIngest {
	t := httpapi.TrialIngest{ID: id, KG: "kg-63033b0ca389c35a", SourceID: "src_inventory", Stage: stage, Read: "incremental", CreatedBy: by,
		Candidate: json.RawMessage(`{"content_hash":"sha256:01","change_class":"mapping","items":[{"kind":"mapping","name":"map_inventory","status":"changed","change":"mapping"}]}`),
		Limits:    json.RawMessage(`{"max_requests":300,"max_records":1000,"max_seconds":120}`), Used: json.RawMessage(`{"requests":0,"records":0,"seconds":0,"limit_reached":null}`),
		StartedAt: irStart, ExpiresAt: irStart.Add(24 * time.Hour)}
	if stage == "succeeded" {
		t.EndedAt = irStart.Add(time.Second)
		t.Report = json.RawMessage(`{"at":"2030-01-02T03:04:05Z","datasets":[],"coverage":{"complete":0,"seen_only":0,"incomplete":0},"identify":{"bound":0,"new_objects":0,"new_keys":0,"dropped":0,"unresolved":0,"lost_claims":0,"left":0,"unsettled":0},"expand":{"everything":0,"old_objects":0,"expand_retiring_new":0},"recompute":{"objects":0,"recompute_retiring_all":0,"empty":0,"left":0,"too_many":0,"unreadable":0,"isolated":0,"multi_source_attributes":0,"decided_by_source_id":0},"links":{"links":0,"missing":0,"ambiguous":0,"conflicts":0,"lost":0},"isolate":{"idents":0,"missing":0,"retiring":0,"cardinality":0},"diff":{"rows":0,"chunks":0,"fingerprint":"000000000000","retired_objects":0,"tally":[]},"problems":[],"other_sources":[],"warnings":[]}`)
		t.Guard = json.RawMessage(`[]`)
		t.Reads, t.Times = json.RawMessage(`[]`), json.RawMessage(`[]`)
		t.End = json.RawMessage(`{"class":null,"code":null,"reason":null}`)
		t.Samples = json.RawMessage(`[{"dataset":"ds_servers","feed":"f_servers","kind":"no_identity","field":"serial_number","row":2}]`)
	}
	return t
}

func trServer(t *testing.T, svc httpapi.TrialIngests, roles ...access.Role) *irEnv {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	cfg := httpapi.Config{Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: roles}, Clock: kernel.NewManualClock(irStart), IDs: kernel.NewSequentialIDs(),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test"}
	if svc != nil {
		cfg.TrialIngests = svc
	}
	srv, err := httpapi.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}
}

func (e *irEnv) trSend(method, target, body string, headers ...string) reply {
	return e.send(sample{method: method, target: target, body: body}, true, headers...)
}

const trStart = `{"kg":"main","source_id":"src_inventory","candidate":{"items":[{"kind":"mapping","name":"map_inventory","body":{"id":"map_inventory"}}]},"limits":{"max_records":50}}`

// [REQ-1513] [REQ-1516] [REQ-1519]
// A viewer may not start a trial. An editor does: the answer is 202 with the address of the trial, the limits of the request reach the service with the caller,
// and the one line of the audit log names who, the source and the candidate and holds no value of the definition.
func TestTrialIngestAnEditorStartsATrialAndItIsAuditedWithoutValues(t *testing.T) {
	fake := trNewFake()
	if r := trServer(t, fake, access.RoleViewer).trSend("POST", "/v1/trial-ingests", trStart); r.status != 403 || fake.next != 0 {
		t.Fatalf("a viewer starts a trial: %d", r.status)
	}
	e := trServer(t, fake, access.RoleEditor)
	r := e.trSend("POST", "/v1/trial-ingests", trStart)
	e.irFits("POST", "/v1/trial-ingests", r)
	data := irData(t, r)
	if r.status != 202 || r.header.Get("Location") != "/v1/trial-ingests/T-000001" || data["stage"] != "receiving" || data["possible_overlaps"] == nil {
		t.Fatalf("a start: %d %v %s", r.status, r.header, r.body)
	}
	if fake.in.Actor != "test-user" || fake.in.KG != "main" || fake.in.SourceID != "src_inventory" || fake.in.Read != "incremental" || fake.in.Ask.MaxRecords != 50 ||
		len(fake.in.Items) != 1 || fake.in.Items[0].Name != "map_inventory" || !fake.in.CanInspect || fake.who.AllowConnection {
		t.Errorf("what reached the service: %+v %+v", fake.in, fake.who)
	}
	lines := e.irAuditsOf("trial_ingest_started")
	if len(lines) != 1 || lines[0]["source_id"] != "src_inventory" || lines[0]["candidate_hash"] != "sha256:01" || lines[0]["change_class"] != "mapping" || lines[0]["actor"] != "test-user" {
		t.Errorf("the audit line: %v", lines)
	}
	if strings.Contains(e.logs.String(), `"id":"map_inventory"`) {
		t.Error("the log holds the document of the candidate")
	}
	if r := trServer(t, nil, access.RoleEditor).trSend("POST", "/v1/trial-ingests", trStart); r.status != 503 || r.json(t)["code"] != "server.feature_disabled" {
		t.Errorf("a server without the service: %d %s", r.status, r.body)
	}
}

func (e *irEnv) irAuditsOf(event string) []map[string]any {
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["audit"] == true && m["event"] == event {
			out = append(out, m)
		}
	}
	return out
}

// [REQ-1513]
// The candidate is items or a branch, one of the two, and the limits are held to the caps of the server: a body that is wrong is told at its place and never
// reaches the service.
func TestTrialIngestABodyThatIsWrongIsToldAtItsPlace(t *testing.T) {
	fake := trNewFake()
	e := trServer(t, fake, access.RoleEditor)
	for name, body := range map[string]string{
		"both":       `{"kg":"main","source_id":"src_inventory","candidate":{"items":[{"kind":"mapping","name":"m","body":{}}],"branch_id":"B-000001"}}`,
		"read":       `{"kg":"main","source_id":"src_inventory","candidate":{"branch_id":"B-000001"},"read":"sometimes"}`,
		"over a cap": `{"kg":"main","source_id":"src_inventory","candidate":{"branch_id":"B-000001"},"limits":{"max_requests":2001}}`,
		"no kg":      `{"source_id":"src_inventory","candidate":{"branch_id":"B-000001"}}`,
		"no source":  `{"kg":"main","source_id":"","candidate":{"branch_id":"B-000001"}}`,
	} {
		if r := e.trSend("POST", "/v1/trial-ingests", body); r.status != 400 && r.status != 422 {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	if fake.next != 0 {
		t.Error("a body that is wrong reached the service")
	}
	// a body with no source says what a trial needs, at the place of the source
	if r := e.trSend("POST", "/v1/trial-ingests", `{"kg":"main"}`); r.status != 422 || !strings.Contains(string(r.body), "/source_id") || !strings.Contains(string(r.body), "source_id is required") || strings.Contains(string(r.body), "to lay over the head") {
		t.Errorf("a trial with no source: %d %s", r.status, r.body)
	}
	// a trial with no candidate tries the definitions the server holds (ADR-0254 decision 5): it is no wrong body
	if r := e.trSend("POST", "/v1/trial-ingests", `{"kg":"main","source_id":"src_inventory"}`); r.status != 202 {
		t.Errorf("a trial of the stored definitions: %d %s", r.status, r.body)
	}
}

// [REQ-1515] [REQ-1516] [REQ-1517]
// What the service refuses is answered with the code the contract names: too many trials (rate_limited.concurrency), a source with a run that is not over
// (conflict.ingest_run_open with the run), a server that cannot make the schema of a trial (server.unavailable, trial_workspace) and a candidate that changes
// the connection of a caller who may not (permission.role_missing).
func TestTrialIngestWhatTheServiceRefusesIsAnsweredWithItsCode(t *testing.T) {
	fake := trNewFake()
	e := trServer(t, fake, access.RoleEditor)
	for _, c := range []struct {
		err    error
		status int
		code   string
		param  string
		want   any
	}{
		{&httpapi.TrialBusy{What: "source", Limit: 1}, 429, "rate_limited.concurrency", "reason", "source"},
		{&httpapi.TrialBusy{What: "server", Limit: 2}, 429, "rate_limited.concurrency", "limit", 2.0},
		{&httpapi.TrialRunOpen{RunNo: 7}, 409, "conflict.ingest_run_open", "run_id", "R-000007"},
		{&httpapi.TrialWorkspaceOff{}, 503, "server.unavailable", "reason", "trial_workspace"},
		{&httpapi.ItemsNeedConnection{Item: 0, Reasons: []string{"connection"}}, 403, "permission.role_missing", "", nil},
	} {
		fake.err = c.err
		r := e.trSend("POST", "/v1/trial-ingests", trStart)
		e.irFits("POST", "/v1/trial-ingests", r)
		doc := r.json(t)
		if r.status != c.status || doc["code"] != c.code {
			t.Errorf("%v: %d %s", c.err, r.status, r.body)
			continue
		}
		if params, _ := doc["params"].(map[string]any); c.param != "" && params[c.param] != c.want {
			t.Errorf("%v: params %v", c.err, params)
		}
	}
}

// [REQ-1516]
// A trial is read by the person who started it and by an admin, and by no one else (it is not found); the samples are for the person who started it, an admin
// reads the trial without them; a list holds the trials of the caller, and an admin's every trial.
func TestTrialIngestATrialIsReadByItsOwnerAndAnAdminAndTheSamplesOnlyByTheOwner(t *testing.T) {
	fake := trNewFake()
	fake.next = 2
	fake.trials[1] = trSample(1, "test-user", "succeeded")
	fake.trials[2] = trSample(2, "someone-else", "succeeded")
	e := trServer(t, fake, access.RoleEditor)
	r := e.trSend("GET", "/v1/trial-ingests/T-000001", "")
	e.irFits("GET", "/v1/trial-ingests/{trial_id}", r)
	data := irData(t, r)
	if r.status != 200 || len(data["samples"].([]any)) != 1 || r.headers["etag"] == "" || data["end"].(map[string]any)["code"] != nil {
		t.Fatalf("a trial of the caller: %d %s", r.status, r.body)
	}
	if again := e.trSend("GET", "/v1/trial-ingests/T-000001", "", "If-None-Match", r.headers["etag"]); again.status != 304 {
		t.Errorf("the same tag again: %d", again.status)
	}
	if r = e.trSend("GET", "/v1/trial-ingests/T-000002", ""); r.status != 404 {
		t.Errorf("a trial of someone else: %d %s", r.status, r.body)
	}
	if r = e.trSend("GET", "/v1/trial-ingests/T-000099", ""); r.status != 404 {
		t.Errorf("a trial that is not there: %d", r.status)
	} else if body := r.json(t); body["params"].(map[string]any)["resource"] != "trial-ingest" || !strings.Contains(body["detail"].(string), "trial-ingest T-000099 does not exist") {
		t.Errorf("a trial that is not there says what is not there, and not a source: %s", r.body)
	}
	r = e.trSend("GET", "/v1/trial-ingests", "")
	e.irFits("GET", "/v1/trial-ingests", r)
	if list, _ := r.json(t)["data"].([]any); r.status != 200 || len(list) != 1 || fake.filter.CreatedBy != "test-user" {
		t.Errorf("the list of an editor: %d %s %+v", r.status, r.body, fake.filter)
	}
	admin := trServer(t, fake, access.RoleAdmin)
	r = admin.trSend("GET", "/v1/trial-ingests/T-000002", "")
	if data = irData(t, r); r.status != 200 || data["samples"] != nil {
		t.Errorf("a trial of someone else read by an admin: %d %s", r.status, r.body)
	}
	r = admin.trSend("GET", "/v1/trial-ingests?filter[stage][equals]=succeeded", "")
	if list, _ := r.json(t)["data"].([]any); r.status != 200 || len(list) != 2 || fake.filter.CreatedBy != "" {
		t.Errorf("the list of an admin: %d %s", r.status, r.body)
	}
}

// [REQ-1513]
// A cancel is asked of the service for a trial of the caller, answered 202 with the address of the trial and written to the audit log; the trial of someone
// else is not found.
func TestTrialIngestACancelIsAskedForATrialOfTheCaller(t *testing.T) {
	fake := trNewFake()
	fake.next = 2
	fake.trials[1] = trSample(1, "test-user", "receiving")
	fake.trials[2] = trSample(2, "someone-else", "receiving")
	e := trServer(t, fake, access.RoleEditor)
	r := e.trSend("POST", "/v1/trial-ingests/T-000001:cancel", "")
	e.irFits("POST", "/v1/trial-ingests/{trial_id}:cancel", r)
	if r.status != 202 || r.header.Get("Location") != "/v1/trial-ingests/T-000001" || irData(t, r)["cancel_asked"] != true || !fake.trials[1].CancelAsked {
		t.Fatalf("a cancel: %d %v %s", r.status, r.header, r.body)
	}
	if got := e.irAuditsOf("trial_ingest_canceled"); len(got) != 1 || got[0]["trial_id"] != "T-000001" {
		t.Errorf("the audit line: %v", got)
	}
	if r = e.trSend("POST", "/v1/trial-ingests/T-000002:cancel", ""); r.status != 404 || fake.trials[2].CancelAsked {
		t.Errorf("a cancel of a trial of someone else: %d", r.status)
	}
}

// [REQ-1519]
// The limits of the server are among its features, so that a screen knows how much a trial may ask for.
func TestTrialIngestTheLimitsAreAmongTheFeaturesOfTheServer(t *testing.T) {
	r := trServer(t, trNewFake(), access.RoleViewer).trSend("GET", "/v1/capabilities", "")
	var found map[string]any
	for _, f := range r.json(t)["data"].(map[string]any)["features"].([]any) {
		if f.(map[string]any)["id"] == "trial_ingests" {
			found = f.(map[string]any)
		}
	}
	limits, _ := found["limits"].(map[string]any)
	if found == nil || found["enabled"] != true || limits["max_requests"] != 300.0 || limits["max_records_cap"] != 20000.0 || limits["max_concurrent"] != 2.0 {
		t.Errorf("the feature: %v", found)
	}
}
