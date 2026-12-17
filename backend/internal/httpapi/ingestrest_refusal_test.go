package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The refusals of the routes of the runs (ADR-0135): a server without the service, a body that cannot be a start, what the service
// refuses and the words it never lets out, and what is not there.

// irClassed is an error that says the class a run that failed with it ends with, as the errors of the assembly of a run do.
type irClassed struct {
	class ingestsvc.EndClass
	err   error
}

func (e irClassed) Error() string                { return e.err.Error() }
func (e irClassed) Unwrap() error                { return e.err }
func (e irClassed) EndClass() ingestsvc.EndClass { return e.class }

// The parts of a real service that its start reaches after it has judged what it accepts: none of them is asked in these tests.
type (
	irStore     struct{ ingestsvc.Store }
	irKGs       struct{ ingestsvc.KGs }
	irNoSources struct{ ingestsvc.Sources }
)

// irShell is a real service of the runs over parts that are never asked, which is enough for a start that is refused before it reads
// anything: for what it accepts, and for a service that is closed.
func irShell(t *testing.T) *ingestsvc.Service {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	svc, err := ingestsvc.New(context.Background(), ingestsvc.Config{Store: irStore{}, KGs: irKGs{}, Sources: irNoSources{}, Registry: reg,
		Keys: graph.NewTestKeyProvider("ir-test-key"), Clock: kernel.NewManualClock(irStart), IDs: kernel.NewSequentialIDs(), Owner: "ir-test"})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

// [REQ-719] [REQ-493]
// A server that was not started with -source-ingestion answers each of the six routes with its own code (503 server.feature_disabled), not
// with the answer of a route that is missing, and only to a caller who may use the route: a viewer who starts a run is refused as a
// viewer, and a caller with no token is refused for it.
func TestIngestRestAServerWithoutTheServiceSaysSo(t *testing.T) {
	operator := irServer(t, nil, access.RoleOperator)
	for template, smp := range map[string]sample{
		"/v1/sources":                   {method: "GET", target: "/v1/sources"},
		"/v1/sources/{source_id}":       {method: "GET", target: "/v1/sources/src_inventory"},
		"/v1/sync-runs":                 {method: "POST", target: "/v1/sync-runs", body: irStartBody},
		"/v1/sync-runs/{run_id}":        {method: "GET", target: "/v1/sync-runs/R-000007"},
		"/v1/sync-runs/{run_id}:cancel": {method: "POST", target: "/v1/sync-runs/R-000007:cancel"},
		"/v1/sync-runs?list":            {method: "GET", target: "/v1/sync-runs"},
	} {
		r := operator.send(smp, true, "Idempotency-Key", "key-00000001")
		operator.irFits(smp.method, strings.TrimSuffix(template, "?list"), r)
		if r.status != http.StatusServiceUnavailable || r.code(t) != "server.feature_disabled" {
			t.Errorf("%s %s without the service: %d %s", smp.method, smp.target, r.status, r.body)
		}
		if r := operator.send(smp, false); r.status != http.StatusUnauthorized {
			t.Errorf("%s %s without the service and without a token: %d", smp.method, smp.target, r.status)
		}
	}
	viewer := irServer(t, nil, access.RoleViewer)
	if r := viewer.send(sample{method: "POST", target: "/v1/sync-runs", body: irStartBody}, true); r.status != http.StatusForbidden {
		t.Errorf("a viewer starts a run on a server without the service: %d %s", r.status, r.body)
	}
	if r := viewer.get("/v1/sources"); r.status != http.StatusServiceUnavailable || r.code(t) != "server.feature_disabled" {
		t.Errorf("a viewer reads the sources of a server without the service: %d %s", r.status, r.body)
	}
}

// [REQ-716]
// A body that cannot be a start is refused as a field of the body (422, with the pointer of each wrong field) and the service is not
// asked: no KG, no source, a source that is no id of a source, a field the start does not have, a body that is no JSON, and a value of the
// wrong type.
func TestIngestRestABodyThatCannotBeAStartIsRefusedAsItsFields(t *testing.T) {
	fake := irNewFake()
	e := irServer(t, fake, access.RoleOperator)
	for body, want := range map[string][]string{
		`{}`:                                    {"/kg", "/source_id"},
		`{"kg":"main","source_id":"Not An Id"}`: {"/source_id"},
		`{"kg":"main","source_id":"a","dry":1}`: {"/dry"},
		`{"kg":1,"source_id":"a"}`:              {"/kg"},
		`{"kg":"main","source_id":"a","accept":"first_apply"}`: {"/accept"},
		`nope`: {""},
	} {
		r := e.irPost("/v1/sync-runs", body, "key-00000001")
		e.irFits("POST", "/v1/sync-runs", r)
		var pointers []string
		for _, f := range r.json(t)["errors"].([]any) {
			pointers = append(pointers, f.(map[string]any)["pointer"].(string))
		}
		if r.status != http.StatusUnprocessableEntity || strings.Join(pointers, ",") != strings.Join(want, ",") {
			t.Errorf("%s: %d %s, want the fields %v", body, r.status, r.body, want)
		}
	}
	if len(fake.starts) != 0 {
		t.Errorf("the service was asked to start %d runs from bodies that were refused", len(fake.starts))
	}
}

// [REQ-716]
// An accept that names no reason the safeguards give is refused with 400 and its own code (invalid_input.accept_invalid) that lists the
// reasons that are, by the service itself: an unknown reason, a word that is no reason code, too many of them. A reason that is one is not
// refused for it. A service that is closing starts nothing and says so (503 server.ingest_service_closed).
func TestIngestRestAnAcceptThatIsNoReasonIsRefusedAndAClosedServiceStartsNothing(t *testing.T) {
	svc := irShell(t)
	e := irServer(t, svc, access.RoleOperator)
	many := `"first_apply"` + strings.Repeat(`,"first_apply"`, ingestsvc.MaxAccept)
	for name, accept := range map[string]string{"unknown": `["not_a_reason"]`, "a word": `["Mass Loss"]`, "too many": `[` + many + `]`} {
		r := e.irPost("/v1/sync-runs", `{"kg":"main","source_id":"src_inventory","accept":`+accept+`}`, "key-0000000"+name[:1])
		e.irFits("POST", "/v1/sync-runs", r)
		allowed, _ := irParams(t, r)["allowed"].([]any)
		if r.status != http.StatusBadRequest || r.code(t) != "invalid_input.accept_invalid" || len(allowed) != len(ingestsvc.AcceptCodes()) || allowed[0] != ingestsvc.AcceptCodes()[0] {
			t.Errorf("an accept of %s: %d %s", name, r.status, r.body)
		}
	}
	if err := svc.Close(time.Second); err != nil {
		t.Fatal(err)
	}
	r := e.irPost("/v1/sync-runs", irStartBody, "key-00000001")
	e.irFits("POST", "/v1/sync-runs", r)
	if r.status != http.StatusServiceUnavailable || r.code(t) != "server.ingest_service_closed" || len(e.irAudits()) != 0 {
		t.Errorf("a start on a service that is closed: %d %s", r.status, r.body)
	}
}

// [REQ-716] [REQ-717] [REQ-414]
// What the service refuses is answered with the code of the contract and the ids the request named, and never with its words, which can
// hold a path or a name of the server's own: those are in the log of the server under the trace id of the answer, for the failures that a
// person cannot mend by asking again (a definition, a secret, the record of runs, a bug).
func TestIngestRestWhatTheServiceRefusesIsAnsweredWithItsOwnCode(t *testing.T) {
	const text = "/srv/data/definitions"
	for _, c := range []struct {
		name   string
		err    error
		status int
		code   string
		params map[string]any
		logged bool
	}{
		{"definitions that cannot be used", irClassed{ingestsvc.EndConfig, kernel.Errorf(kernel.CodeInvalidValue, "the definitions in "+text+" do not compile")}, 409,
			"conflict.ingest_config_error", map[string]any{"code": string(kernel.CodeInvalidValue)}, true},
		{"a source the server does not read", irClassed{ingestsvc.EndConfig, kernel.Errorf(ingestsvc.CodeSourceNotOnServer, "reads files from "+text)}, 409,
			"conflict.ingest_config_error", map[string]any{"code": string(ingestsvc.CodeSourceNotOnServer)}, true},
		{"a name of the database that does not resolve", irClassed{ingestsvc.EndTransient, kernel.Errorf(ingestsvc.CodeOwnDatabaseUnresolved, "cannot look up "+text)}, 503,
			"server.unavailable", nil, true},
		{"a bug", errors.New("the product met a state at " + text), 500, "server.internal", nil, true},
		{"a server that is closing", kernel.Errorf(ingestsvc.CodeServiceClosed, "going down"), 503, "server.ingest_service_closed", nil, false},
		{"a run that ended in the meantime", kernel.Errorf(ingestsvc.CodeRunOpen, "the run ended in the meantime"), 409, "conflict.ingest_run_open", nil, false},
		{"an open run", &ingestsvc.OpenRunError{Existing: 7}, 409, "conflict.ingest_run_open", map[string]any{"run_id": "R-000007"}, false},
		{"a KG that is not there", kernel.Errorf(graph.CodeKGNotFound, "no KG"), 404, "not_found.resource", map[string]any{"resource": "kg", "id": "main"}, false},
		{"a source that is not there", kernel.Errorf(kernel.CodeNotFound, "no source at "+text), 404, "not_found.resource",
			map[string]any{"resource": "source", "id": "src_inventory"}, false},
		{"definitions that hold no source", irClassed{ingestsvc.EndConfig, kernel.Errorf(kernel.CodeNotFound, "the store of "+text+" holds no source")}, 404,
			"not_found.resource", map[string]any{"resource": "source", "id": "src_inventory"}, false},
	} {
		fake := irNewFake()
		fake.irFailing("Start", 0, c.err)
		e := irServer(t, fake, access.RoleOperator)
		r := e.irPost("/v1/sync-runs", irStartBody, "key-00000001")
		e.irFits("POST", "/v1/sync-runs", r)
		if r.status != c.status || r.code(t) != c.code || strings.Contains(string(r.body), text) {
			t.Errorf("%s: %d %s", c.name, r.status, r.body)
		}
		params := irParams(t, r)
		for k, want := range c.params {
			if params[k] != want {
				t.Errorf("%s: the param %s is %v, want %v", c.name, k, params[k], want)
			}
		}
		if c.params == nil && params != nil {
			t.Errorf("%s: params %v, want none", c.name, params)
		}
		logged := strings.Contains(e.logs.String(), text) && strings.Contains(e.logs.String(), r.header.Get("X-Trace-Id"))
		if logged != c.logged {
			t.Errorf("%s: the words of the error are in the log: %v, want %v", c.name, logged, c.logged)
		}
		if len(e.irAudits()) != 0 {
			t.Errorf("%s: a start that was refused has an audit line", c.name)
		}
	}
}

// [REQ-220] [REQ-418]
// A start that met a run waiting for its first-apply review is answered with why and when to send again, in the params and in the header Retry-After: the
// sender that is told it was not taken in knows to keep what it sent (ADR-0218).
func TestIngestRestAStartThatMetARunWaitingForItsReviewSaysWhenToComeBack(t *testing.T) {
	fake := irNewFake()
	fake.irFailing("Start", 0, &ingestsvc.OpenRunError{Existing: 7, Reason: ingestsvc.ReasonAwaitingReview, RetryAfter: 90 * time.Minute})
	e := irServer(t, fake, access.RoleOperator)
	r := e.irPost("/v1/sync-runs", irStartBody, "key-00000001")
	e.irFits("POST", "/v1/sync-runs", r)
	params := irParams(t, r)
	if r.status != 409 || r.code(t) != "conflict.ingest_run_open" || params["run_id"] != "R-000007" || params["reason"] != "awaiting_review" || params["retry_after_seconds"] != 5400.0 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if got := r.header.Get("Retry-After"); got != "5400" {
		t.Errorf("Retry-After is %q, want 5400", got)
	}
}

// [REQ-717]
// What is not there is not found, with what the request named: a run whose number is no number or is not a run, a source that is not
// in the definitions, a KG that a filter or a start names and that does not exist; a path that is not a cancel is no route.
func TestIngestRestWhatIsNotThereIsNotFound(t *testing.T) {
	fake := irNewFake()
	fake.sources = irSources()
	fake.irPut(irRun(7, "src_inventory", "receiving"))
	e := irServer(t, fake, access.RoleOperator)
	for _, c := range []struct {
		method, target, template string
		resource, id             string
	}{
		{"GET", "/v1/sync-runs/R-000099", "/v1/sync-runs/{run_id}", "sync-run", "R-000099"},
		{"GET", "/v1/sync-runs/abc", "/v1/sync-runs/{run_id}", "sync-run", "abc"},
		{"GET", "/v1/sync-runs/R-000000", "/v1/sync-runs/{run_id}", "sync-run", "R-000000"},
		{"GET", "/v1/sync-runs/-3", "/v1/sync-runs/{run_id}", "sync-run", "-3"},
		{"POST", "/v1/sync-runs/R-000099:cancel", "/v1/sync-runs/{run_id}:cancel", "sync-run", "R-000099"},
		{"POST", "/v1/sync-runs/abc:cancel", "/v1/sync-runs/{run_id}:cancel", "sync-run", "abc"},
		{"GET", "/v1/sources/src_none", "/v1/sources/{source_id}", "source", "src_none"},
		{"GET", "/v1/sync-runs?filter[kg][equals]=other", "/v1/sync-runs", "kg", "other"},
	} {
		r := e.send(sample{method: c.method, target: c.target}, true, "Idempotency-Key", "key-00000001")
		e.irFits(c.method, c.template, r)
		params := irParams(t, r)
		if r.status != http.StatusNotFound || r.code(t) != "not_found.resource" || params["resource"] != c.resource || params["id"] != c.id {
			t.Errorf("%s %s: %d %s", c.method, c.target, r.status, r.body)
		}
	}
	for _, target := range []string{"/v1/sync-runs/R-000007:other", "/v1/sync-runs/:cancel"} {
		r := e.send(sample{method: "POST", target: target}, true, "Idempotency-Key", "key-00000001")
		if r.status != http.StatusNotFound || irParams(t, r)["resource"] != "route" {
			t.Errorf("POST %s: %d %s", target, r.status, r.body)
		}
	}
	if r := e.get("/v1/sync-runs/R-000007?colour=red"); r.status != http.StatusBadRequest || r.code(t) != "invalid_input.param_unknown" {
		t.Errorf("a read of a run with a parameter: %d %s", r.status, r.body)
	}
	if len(fake.cancels) != 0 || len(e.irAudits()) != 0 {
		t.Errorf("a cancel of what is not there reached the service: %v %v", fake.cancels, e.irAudits())
	}
}

// [REQ-717]
// A read or a cancel that the service fails is a failure of the server (the record of runs cannot answer, or a bug), told as such, with
// the words in the log and not in the answer; the changes that went through before the failure are kept and written in the audit log.
func TestIngestRestAFailureOfTheServiceIsTheServersAndNotTheCallers(t *testing.T) {
	const text = "the record of runs at /srv/x broke"
	broken := errors.New(text)
	for _, c := range []struct {
		call, method, target string
		skip                 int
		audits               int
	}{
		{"Get", "GET", "/v1/sync-runs/R-000007", 0, 0},
		{"List", "GET", "/v1/sync-runs", 0, 0},
		{"Sources", "GET", "/v1/sources", 0, 0},
		{"Source", "GET", "/v1/sources/src_inventory", 0, 0},
		{"Get", "POST", "/v1/sync-runs", 0, 1},
		{"Cancel", "POST", "/v1/sync-runs/R-000007:cancel", 0, 0},
		{"Get", "POST", "/v1/sync-runs/R-000007:cancel", 1, 1},
	} {
		fake := irNewFake()
		fake.sources = irSources()
		fake.irPut(irRun(7, "src_inventory", "receiving"))
		fake.irFailing(c.call, c.skip, broken)
		e := irServer(t, fake, access.RoleOperator)
		smp := sample{method: c.method, target: c.target}
		if c.target == "/v1/sync-runs" && c.method == "POST" {
			smp.body = irStartBody
		}
		r := e.send(smp, true, "Idempotency-Key", "key-00000001")
		if r.status != http.StatusInternalServerError || r.code(t) != "server.internal" || strings.Contains(string(r.body), "/srv/x") ||
			!strings.Contains(e.logs.String(), "/srv/x") || len(e.irAudits()) != c.audits {
			t.Errorf("%s %s with a failing %s: %d %s audits=%d", c.method, c.target, c.call, r.status, r.body, len(e.irAudits()))
		}
	}
}
