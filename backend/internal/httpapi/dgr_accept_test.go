package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The tests of the route that takes a KG back to the definitions of the server (ADR-0164). Every helper and type here starts with dgr and
// declares no method of a name the other tests of this folder use. The KGs, the hashes and the numbers are made up.

// dgrAcceptFake is the port: it says what it was asked and answers what it is told.
type dgrAcceptFake struct {
	asked  []string
	answer httpapi.KGAccepted
	err    error
}

func (f *dgrAcceptFake) AcceptKGDefinitions(_ context.Context, kg string, dryRun bool) (httpapi.KGAccepted, error) {
	if dryRun {
		kg += " dry"
	}
	f.asked = append(f.asked, kg)
	return f.answer, f.err
}

// dgrStateRefusal is a refusal for the state of the KG.
type dgrStateRefusal struct{ error }

func (r dgrStateRefusal) AcceptState() string { return "lease_held" }

// dgrMismatch is a refusal of the storage with its reason.
type dgrMismatch struct{ error }

func (m dgrMismatch) MismatchReason() string { return "generator_ahead" }

// dgrServer puts the port behind a server whose caller holds the roles; a nil port is a server whose store keeps no record of the
// definitions of its KGs.
func dgrServer(t *testing.T, port httpapi.KGAcceptance, roles ...access.Role) *harness {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	cfg := httpapi.Config{Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: roles}, Clock: kernel.NewManualClock(irStart),
		IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test"}
	if port != nil {
		cfg.Accept = port
	}
	srv, err := httpapi.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}
}

const dgrRoute = "/v1/kgs/{kg}/definitions:accept"

// dgrAsk posts an acceptance of the KG main with the body and a key ("" sends none), and checks the answer against the contract.
func dgrAsk(t *testing.T, h *harness, body, key string) reply {
	t.Helper()
	headers := []string{"Idempotency-Key", key} // an empty key is an empty header: the call has none
	r := h.send(sample{method: http.MethodPost, target: "/v1/kgs/main/definitions:accept", body: body}, true, headers...)
	if err := contractValidator(t).ValidateResponse(http.MethodPost, dgrRoute, r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Errorf("the answer does not fit the contract: %v: %s", err, r.body)
	}
	return r
}

// [REQ-813] [REQ-244]
// An operator's acceptance answers what the port found and did: the two sides, the change from which the KG writes with the server's
// definitions, and what leaves the rows of now; a dry run is asked as one and answers would_accept; an acceptance that wrote leaves an
// audit line. The answers fit the contract.
func TestDgrAnAcceptanceAnswersWhatItFoundAndDid(t *testing.T) {
	side := func(no int64, std string) httpapi.KGDefinitionSide {
		return httpapi.KGDefinitionSide{SetNo: no, SetHash: strings.Repeat("a", 64), ModelHash: strings.Repeat("b", 64), Standard: std}
	}
	fake := &dgrAcceptFake{answer: httpapi.KGAccepted{KG: "kg-0000000000000001", Outcome: httpapi.AcceptWould, From: side(3, strings.Repeat("c", 64)),
		To: side(3, ""), Leaving: []httpapi.KGLeaving{{TypeNo: 45, Type: "PhysicalServer", Attrs: []int{240}, Objects: 12}, {TypeNo: 900, Whole: true, Objects: 3, Estimated: true}}}}
	h := dgrServer(t, fake, access.RoleOperator)
	r := dgrAsk(t, h, `{"dry_run":true}`, "dgr-key-0001")
	data := irData(t, r)
	leaving, _ := data["leaving"].([]any)
	if r.status != http.StatusOK || data["outcome"] != "would_accept" || data["dry_run"] != true || data["from_change_seq"] != nil || len(leaving) != 2 ||
		data["to"].(map[string]any)["standard_model_hash"] != nil || leaving[1].(map[string]any)["object_type"] != nil {
		t.Fatalf("the dry run: %d %s", r.status, r.body)
	}
	fake.answer.Outcome, fake.answer.FromSeq = httpapi.AcceptDone, 41
	r = dgrAsk(t, h, `{}`, "dgr-key-0002")
	if data = irData(t, r); data["outcome"] != "accepted" || data["dry_run"] != false || data["from_change_seq"] != float64(41) {
		t.Fatalf("the acceptance: %d %s", r.status, r.body)
	}
	if strings.Join(fake.asked, ",") != "main dry,main" || !strings.Contains(h.logs.String(), `"event":"kg_definitions_accepted"`) {
		t.Fatalf("asked %v, log %s", fake.asked, h.logs.String())
	}
	if again := dgrAsk(t, h, `{}`, "dgr-key-0002"); again.status != http.StatusOK || again.header.Get("Idempotent-Replayed") != "true" || len(fake.asked) != 2 {
		t.Fatalf("the same key again: %d %v", again.status, fake.asked)
	}
}

// [REQ-813]
// What cannot be accepted: a caller who is not an operator, a request without its key or with a field that is not one, a KG whose state
// does not allow it now (its lease is held), a storage that cannot be taken back (with the reason and the message), a KG that is not
// there, a store that keeps no record of the definitions of its KGs, and an error of the port. None asks the port more than once.
func TestDgrAnAcceptanceIsRefusedWithTheCodeOfItsReason(t *testing.T) {
	fake := &dgrAcceptFake{}
	if r := dgrAsk(t, dgrServer(t, fake, access.RoleViewer), `{}`, "dgr-key-0003"); r.status != http.StatusForbidden {
		t.Fatalf("a viewer: %d %s", r.status, r.body)
	}
	h := dgrServer(t, fake, access.RoleOperator)
	if r := dgrAsk(t, h, `{}`, ""); r.code(t) != "invalid_input.idempotency_key_required" {
		t.Fatalf("no key: %s", r.body)
	}
	if r := dgrAsk(t, h, `{"dry":true}`, "dgr-key-0004"); r.status != http.StatusBadRequest && r.status != http.StatusUnprocessableEntity {
		t.Fatalf("a field that is not one: %d %s", r.status, r.body)
	}
	for _, c := range []struct {
		err    error
		status int
		code   string
		param  string
	}{
		{dgrStateRefusal{errors.New("the lease of the KG is held")}, http.StatusConflict, "conflict.state_not_allowed", "lease_held"},
		{dgrMismatch{kernel.Errorf("pgstore_schema_mismatch", "a newer build made it; restore the backup made before the upgrade")}, http.StatusConflict,
			"conflict.kg_schema_mismatch", "generator_ahead"},
		{kernel.Errorf(graph.CodeKGNotFound, "no KG"), http.StatusNotFound, "not_found.resource", ""},
		{errors.New("the database is gone"), http.StatusInternalServerError, "server.internal", ""},
	} {
		fake.err = c.err
		r := dgrAsk(t, h, `{}`, "dgr-key-"+c.code)
		params := irParams(t, r)
		if r.status != c.status || r.code(t) != c.code || (c.param != "" && params["reason"] != c.param) {
			t.Errorf("%v: %d %s", c.err, r.status, r.body)
		}
		if c.code == "conflict.kg_schema_mismatch" && !strings.Contains(params["message"].(string), "backup") {
			t.Errorf("the message of the refusal: %s", r.body)
		}
	}
	if len(fake.asked) != 4 {
		t.Fatalf("the port was asked %d times", len(fake.asked))
	}
	// a body of no length said that runs past the limit of the server is refused while it is read, before the port is asked
	big := httptest.NewRequest(http.MethodPost, "/v1/kgs/main/definitions:accept", io.MultiReader(strings.NewReader(`{"dry_run":true,"x":"`),
		strings.NewReader(strings.Repeat("a", int(httpapi.DefaultMaxBodyBytes))), strings.NewReader(`"}`)))
	for _, kv := range [][2]string{{"Authorization", "Bearer " + testToken}, {"Idempotency-Key", "dgr-key-0006"}, {"Content-Type", "application/json"}} {
		big.Header.Set(kv[0], kv[1])
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, big)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "invalid_input.body_too_large") || len(fake.asked) != 4 {
		t.Fatalf("a body past the limit: %d %s", rec.Code, rec.Body.String())
	}
	r := dgrAsk(t, dgrServer(t, nil, access.RoleOperator), `{}`, "dgr-key-0005")
	if r.status != http.StatusServiceUnavailable || r.code(t) != "server.feature_disabled" || irParams(t, r)["feature"] != "definitions_accept" {
		t.Fatalf("a store without the record: %d %s", r.status, r.body)
	}
}
