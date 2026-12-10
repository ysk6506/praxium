package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The tests of the routes of the definitions a server holds (ADR-0162), over a following the test makes up. The sets are made up. Every
// helper and type they add starts with rld; the type implements httpapi.DefinitionsService, whose method names no other test file of this
// folder declares or calls.

// rldDefs is a following that answers what the test says and counts the reloads.
type rldDefs struct {
	mu      sync.Mutex
	st      httpapi.DefinitionsStatus
	err     error
	reloads int
}

func (d *rldDefs) Reload(context.Context) (httpapi.DefinitionsStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloads++
	return d.st, d.err
}

func (d *rldDefs) Status(context.Context) (httpapi.DefinitionsStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st, d.err
}

func (d *rldDefs) Summary() httpapi.DefinitionsSummary {
	return httpapi.DefinitionsSummary{HeldNo: 12, HeadFollowed: false, KGsNotFollowed: 1}
}

// rldHarness is a server with the following of the test, for a caller of the roles; with no role, a server that has not started yet.
func rldHarness(t *testing.T, defs httpapi.DefinitionsService, roles ...access.Role) *harness {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: roles}, Definitions: defs,
		Clock: kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)), IDs: kernel.NewSequentialIDs(),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if len(roles) > 0 {
		srv.MarkStarted()
	}
	return &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}
}

// [REQ-796] [REQ-797]
// The status is for every role that reads and says what the following says, in the words of the contract; the reload is for operators
// (403 for a viewer), needs an Idempotency-Key, gives the first answer again for the same key without following again, and is kept in the
// audit log. The readiness probe says the summary. A following that fails is a server error that names nothing of it, and one that did
// not end in time is 503.
func TestRldTheRoutesOfTheDefinitionsSayWhatTheFollowingSays(t *testing.T) {
	head := httpapi.DefinitionSetRef{No: 13, Hash: strings.Repeat("ab", 32)}
	defs := &rldDefs{st: httpapi.DefinitionsStatus{Store: "file", Held: httpapi.DefinitionSetRef{No: 12, Hash: strings.Repeat("cd", 32)}, Head: &head,
		Failure: &httpapi.DefinitionsFailure{Code: "kgs_not_added", Message: "a KG could not be brought to the set"}, CheckedAt: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC),
		KGs: []httpapi.KGDefinitions{{KG: "kg-0000000000000001", Name: "main", Applied: httpapi.DefinitionSetRef{No: 12, Hash: strings.Repeat("cd", 32)}, FromSeq: 41,
			State: "not_additive", Reason: "not_additive: the shape conflicts"}, {KG: "kg-0000000000000002", Name: "lab", Applied: httpapi.DefinitionSetRef{No: 12,
			Hash: strings.Repeat("cd", 32)}, FromSeq: 3, State: "followed"}}}}
	validator := contractValidator(t)
	viewer := rldHarness(t, defs, access.RoleViewer)
	r := viewer.get("/v1/definitions-status")
	if err := validator.ValidateResponse("GET", "/v1/definitions-status", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil || r.status != http.StatusOK {
		t.Fatalf("the status: %d %v %s", r.status, err, r.body)
	}
	data := r.json(t)["data"].(map[string]any)
	kg := data["kgs"].([]any)[0].(map[string]any)
	if data["definition_store"] != "file" || data["head"].(map[string]any)["set_no"] != float64(13) || data["failure"].(map[string]any)["code"] != "kgs_not_added" ||
		kg["state"] != "not_additive" || kg["applied_set_no"] != float64(12) || kg["from_seq"] != float64(41) || data["checked_at"] != "2030-01-02T03:04:05Z" {
		t.Errorf("the status says: %s", r.body)
	}
	if followed := data["kgs"].([]any)[1].(map[string]any); followed["state"] != "followed" || followed["reason"] != nil {
		t.Errorf("a KG that writes with the set held has no reason: %v", followed)
	}
	if r := viewer.get("/v1/definitions-status?limit=3"); r.status != http.StatusBadRequest {
		t.Errorf("the status takes no parameter: %d %s", r.status, r.body)
	}
	if r := viewer.do(http.MethodPost, "/v1/definitions:reload", true, "Idempotency-Key", "rld-key-0001"); r.status != http.StatusForbidden || defs.reloads != 0 {
		t.Fatalf("a viewer's reload: %d, %d reloads", r.status, defs.reloads)
	}
	ready := viewer.get("/v1/health/ready").json(t)["data"].(map[string]any)["definitions"].(map[string]any)
	if ready["held_set_no"] != float64(12) || ready["head_followed"] != false || ready["kgs_not_followed"] != float64(1) {
		t.Errorf("the readiness says: %v", ready)
	}

	operator := rldHarness(t, defs, access.RoleOperator)
	if r := operator.do(http.MethodPost, "/v1/definitions:reload", true); r.status != http.StatusBadRequest || defs.reloads != 0 {
		t.Fatalf("a reload without a key: %d %s", r.status, r.body)
	}
	r = operator.do(http.MethodPost, "/v1/definitions:reload", true, "Idempotency-Key", "rld-key-0001")
	if err := validator.ValidateResponse("POST", "/v1/definitions:reload", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil || r.status != http.StatusOK ||
		defs.reloads != 1 {
		t.Fatalf("an operator's reload: %d %v %s", r.status, err, r.body)
	}
	if again := operator.do(http.MethodPost, "/v1/definitions:reload", true, "Idempotency-Key", "rld-key-0001"); again.status != http.StatusOK ||
		again.header.Get("Idempotent-Replayed") != "true" || defs.reloads != 1 {
		t.Fatalf("the same reload again: %d, %d reloads", again.status, defs.reloads)
	}
	if !strings.Contains(operator.logs.String(), `"event":"definitions_reloaded"`) {
		t.Errorf("the reload is not in the audit log: %s", operator.logs.String())
	}
	defs.err = errors.New("the store went away at /srv/x")
	if r := operator.get("/v1/definitions-status"); r.status != http.StatusInternalServerError || r.code(t) != "server.internal" || strings.Contains(string(r.body), "/srv/x") {
		t.Errorf("a following that fails: %d %s", r.status, r.body)
	}
	starting := rldHarness(t, defs)
	if r := starting.do(http.MethodGet, "/v1/health/started", false); r.status != http.StatusServiceUnavailable || r.code(t) != "server.unavailable" {
		t.Errorf("a server that has not started yet: %d %s", r.status, r.body)
	}
	defs.err = context.DeadlineExceeded
	if r := operator.do(http.MethodPost, "/v1/definitions:reload", true, "Idempotency-Key", "rld-key-0002"); r.status != http.StatusServiceUnavailable {
		t.Errorf("a reload that did not end in time: %d %s", r.status, r.body)
	} else if !strings.Contains(string(r.body), `"reason":"timeout"`) {
		// the reason of a server.unavailable is a word of the code, not a sentence (ADR-0214)
		t.Errorf("a reload that did not end in time says its reason as a word: %s", r.body)
	}
}
