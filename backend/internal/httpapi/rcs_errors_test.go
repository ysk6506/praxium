package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/contract"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

// The one error body of ADR-0253 decision 2: a problem document of RFC 9457 with its members at the top level (type, title, status, detail, instance) and
// the extension members code, fix, trace_id, params?, errors?[], current_etag?, changed_fields?. The sweeps below send to every operation of the contract what
// makes it fail in the ways a caller can make it fail, and hold every answer to the same body.

var errorKeys = []string{"type", "title", "status", "detail", "instance", "code", "fix", "params", "trace_id", "errors", "current_etag", "changed_fields"}

// errorBody reads the error object of an answer and says what is wrong with the answer.
func errorBody(r reply, known map[string]contract.ProblemCode) (map[string]any, []string) {
	var wrong []string
	if !strings.HasPrefix(r.header.Get("Content-Type"), "application/problem+json") {
		wrong = append(wrong, "media type "+r.header.Get("Content-Type"))
	}
	var body map[string]any
	if err := json.Unmarshal(r.body, &body); err != nil {
		return nil, append(wrong, "not JSON")
	}
	e := body
	if _, wrapped := body["error"]; wrapped {
		return nil, append(wrong, "the members are nested under error")
	}
	for key := range e {
		if !slices.Contains(errorKeys, key) {
			wrong = append(wrong, "unknown key "+key)
		}
	}
	code, _ := e["code"].(string)
	entry, ok := known[code]
	if !ok {
		wrong = append(wrong, "code "+code+" is outside the catalogue")
	} else if int(e["status"].(float64)) != entry.Status || entry.Status != r.status {
		wrong = append(wrong, "status differs from the catalogue or the answer")
	}
	for _, key := range []string{"type", "title", "detail"} {
		if s, _ := e[key].(string); strings.TrimSpace(s) == "" {
			wrong = append(wrong, "no "+key)
		}
	}
	if e["type"] != "/v1/problems/"+code {
		wrong = append(wrong, "type does not point at the code")
	}
	if _, has := e["message"]; has {
		wrong = append(wrong, "message duplicates detail")
	}
	if s, _ := e["fix"].(string); strings.TrimSpace(s) == "" {
		wrong = append(wrong, "no fix")
	}
	if e["trace_id"] != r.header.Get("X-Trace-Id") || e["trace_id"] == "" {
		wrong = append(wrong, "trace_id differs from the header")
	}
	if p, present := e["params"]; present {
		if _, isObject := p.(map[string]any); !isObject {
			wrong = append(wrong, "params is not an object")
		}
	}
	if list, present := e["errors"]; present {
		items, _ := list.([]any)
		if len(items) == 0 {
			wrong = append(wrong, "errors is empty")
		}
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			// the pointer of the whole body is the empty string (RFC 6901), so it has to be there and may be empty
			if _, ok := item["pointer"].(string); !ok {
				wrong = append(wrong, "an entry of errors has no pointer")
			}
			for _, key := range []string{"code", "message"} {
				if s, _ := item[key].(string); s == "" {
					wrong = append(wrong, "an entry of errors has no "+key)
				}
			}
			// the message of a field is a sentence a person reads, never the code or a bare token such as unknown_field
			if msg, _ := item["message"].(string); msg == item["code"] || !strings.Contains(strings.TrimSpace(msg), " ") {
				wrong = append(wrong, "the message of an entry of errors is not a sentence: "+msg)
			}
		}
	}
	if r.status == http.StatusForbidden {
		// every 403 says what the caller lacks (params.missing, a list of words) and, for a refusal for a role, the roles it holds
		p, _ := e["params"].(map[string]any)
		if list, ok := p["missing"].([]any); !ok || len(list) == 0 {
			wrong = append(wrong, "a 403 has no params.missing")
		}
	}
	if r.status == http.StatusPreconditionFailed {
		if _, ok := e["current_etag"].(string); !ok {
			wrong = append(wrong, "a 412 has no current_etag")
		}
		// changed_fields is there only when the server knows what changed; when it is there it is a list of pointers (empty: nothing differs)
		if list, present := e["changed_fields"]; present {
			if _, isList := list.([]any); !isList {
				wrong = append(wrong, "changed_fields is not a list")
			}
		}
	}
	return e, wrong
}

func catalogue() map[string]contract.ProblemCode {
	known := map[string]contract.ProblemCode{}
	for _, p := range contract.ProblemCodes() {
		known[p.Code] = p
	}
	return known
}

// raw sends a request of any shape (a content type, a method, a body) and answers like harness.send.
func (h *harness) raw(method, target, body string, withToken bool, headers ...string) reply {
	h.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if withToken {
		req.Header.Set("Authorization", "Bearer "+testToken)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	flat := map[string]string{}
	for k, v := range rec.Header() {
		flat[strings.ToLower(k)] = v[0]
	}
	return reply{status: rec.Code, header: rec.Header(), body: rec.Body.Bytes(), headers: flat}
}

// [REQ-1864] [REQ-1865]
func TestEveryFailureOfEveryRouteIsTheOneErrorBody(t *testing.T) {
	known := catalogue()
	world := newSampleHarness(t, access.RoleViewer)
	seen := map[int]int{}
	check := func(label string, r reply) {
		t.Helper()
		if r.status < 400 {
			return
		}
		seen[r.status]++
		if _, wrong := errorBody(r, known); len(wrong) > 0 {
			t.Errorf("%s: %d %s: %s", label, r.status, strings.Join(wrong, "; "), r.body)
		}
	}
	for _, op := range derivedOperations(t) {
		key := op.Method + " " + op.Path
		smp, err := sampleOf(op)
		if err != nil {
			t.Fatal(err)
		}
		// the answer the sample is expected to get (most of them are 403 or 503 in the world of the samples)
		check(key+" sample", world.send(smp, true))
		// no token
		if !slices.Contains(op.Roles, "anonymous") {
			check(key+" without a token", world.raw(op.Method, smp.target, smp.body, false, "Content-Type", "application/json", "Idempotency-Key", "rcs-key-00000001"))
		}
		// a method the path does not have
		check(key+" with a method it lacks", world.raw("TRACE", smp.target, "", true))
		// a media type the server does not answer in
		check(key+" accept", world.raw(op.Method, smp.target, smp.body, true, "Accept", "text/html", "Content-Type", "application/json", "Idempotency-Key", "rcs-key-00000002"))
		if op.Method == http.MethodPost || op.Method == http.MethodPut || op.Method == http.MethodPatch {
			check(key+" body that is not JSON", world.raw(op.Method, smp.target, "{not json", true, "Content-Type", "application/json", "Idempotency-Key", "rcs-key-00000003"))
			check(key+" media type of the body", world.raw(op.Method, smp.target, smp.body, true, "Content-Type", "text/plain", "Idempotency-Key", "rcs-key-00000004"))
			check(key+" empty body", world.raw(op.Method, smp.target, "{}", true, "Content-Type", "application/json", "Idempotency-Key", "rcs-key-00000005"))
		}
		// a path parameter that names nothing
		if strings.Contains(op.Path, "{") && !strings.Contains(op.Path, "{kg}") {
			bad := pathParam.ReplaceAllString(op.Path, "no-such-thing")
			check(key+" unknown id", world.raw(op.Method, bad, smp.body, true, "Content-Type", "application/json", "Idempotency-Key", "rcs-key-00000006"))
		}
	}
	check("unknown path", world.raw(http.MethodGet, "/v1/no/such/path", "", true))
	check("unknown path without a token", world.raw(http.MethodGet, "/v1/no/such/path", "", false))
	check("bad token", world.raw(http.MethodGet, "/v1/roles", "", false, "Authorization", "Bearer wrong-token-value-0000"))
	check("query string", world.raw(http.MethodGet, "/v1/layers?colour=red", "", true))
	for _, status := range []int{400, 401, 403, 404, 405, 406, 415, 422, 503} {
		if seen[status] == 0 {
			t.Errorf("the sweep reached no %d: it holds the answers to the rule only for the statuses it reached", status)
		}
	}
}

// [REQ-1864]
func TestEveryDeclaredErrorResponseOfTheContractIsTheOneBody(t *testing.T) {
	known := catalogue()
	bodies := map[string]bool{}
	for _, op := range derivedOperations(t) {
		responses, _ := cachedOperation(op)["responses"].(map[string]any)
		for status, raw := range responses {
			if status[0] != '4' && status[0] != '5' {
				continue
			}
			node, _ := raw.(map[string]any)
			node = deref(t, node)
			content, _ := node["content"].(map[string]any)
			if _, other := content["application/json"]; other || len(content) != 1 {
				t.Errorf("%s %s %s declares an error in a media type other than application/problem+json", op.Method, op.Path, status)
			}
			media, _ := content["application/problem+json"].(map[string]any)
			schema, _ := media["schema"].(map[string]any)
			if schema["$ref"] != "#/components/schemas/Problem" {
				t.Errorf("%s %s %s: the schema of a declared error is %v, want Problem", op.Method, op.Path, status, schema["$ref"])
				continue
			}
			e, _ := media["example"].(map[string]any)
			code, _ := e["code"].(string)
			if entry, ok := known[code]; !ok || entry.Status != atoiStatus(status) {
				t.Errorf("%s %s %s: its example has the code %q", op.Method, op.Path, status, code)
			}
			if s, _ := e["fix"].(string); s == "" {
				t.Errorf("%s %s %s: its example has no fix", op.Method, op.Path, status)
			}
			bodies[status] = true
		}
	}
	if len(bodies) == 0 {
		t.Fatal("no declared error response found")
	}
}

func atoiStatus(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

// [REQ-1864]
func TestAFieldErrorHasItsMessageAndAFailedPreconditionSaysWhatChanged(t *testing.T) {
	e := gsServer(t, gsNew(), access.RoleOperator)
	if r := gsSend(e, http.MethodPost, "/v1/graph-stores", gsStoreBody, "key-00000020"); r.status != http.StatusCreated {
		t.Fatalf("make: %d %s", r.status, r.body)
	}
	tag := e.get("/v1/graph-stores/falkor-main").header.Get("ETag")
	r := gsSend(e, http.MethodPatch, "/v1/graph-stores/falkor-main", `{"addr":"other.example.test:6379"}`, `"stale"`)
	body, wrong := errorBody(r, catalogue())
	if r.status != http.StatusPreconditionFailed || len(wrong) > 0 {
		t.Fatalf("a stale tag: %d %v %s", r.status, wrong, r.body)
	}
	if body["current_etag"] != tag || r.header.Get("ETag") != tag {
		t.Errorf("a 412 gives the tag now: %v and %q, want %s", body["current_etag"], r.header.Get("ETag"), tag)
	}
	// a graph store keeps no earlier form, so the server cannot say what changed and leaves changed_fields out; an empty list would say "nothing changed"
	if _, told := body["changed_fields"]; told {
		t.Errorf("a 412 that cannot tell what changed has no changed_fields: %s", r.body)
	}
	// a change that is wrong in a field says which field and why, in words
	bad := gsSend(e, http.MethodPost, "/v1/graph-stores", `{"id":"","addr":""}`, "key-00000021")
	got, wrong := errorBody(bad, catalogue())
	if bad.status != http.StatusUnprocessableEntity || len(wrong) > 0 {
		t.Fatalf("a wrong body: %d %v %s", bad.status, wrong, bad.body)
	}
	if list, _ := got["errors"].([]any); len(list) == 0 {
		t.Errorf("a 422 lists the wrong fields: %s", bad.body)
	}
}

// [REQ-1862]
func TestAnAnonymousRouteIsLimitedByTheAddressOfTheCallerToo(t *testing.T) {
	world := buildKGWorld(t, kgOptions{calls: httpapi.Limits{PerSecond: 0.001, Burst: 2, Concurrent: 8}}, access.RoleViewer)
	var last reply
	for i := 0; i < 6; i++ {
		last = world.raw(http.MethodGet, "/v1/health/live", "", false)
		if last.status == http.StatusTooManyRequests {
			break
		}
	}
	if last.status != http.StatusTooManyRequests {
		t.Fatalf("the sixth call of an anonymous caller is not limited: %d %s", last.status, last.body)
	}
	if _, wrong := errorBody(last, catalogue()); len(wrong) > 0 {
		t.Errorf("the 429: %v %s", wrong, last.body)
	}
	if last.header.Get("Retry-After") == "" {
		t.Errorf("a 429 says when to try again: %v", last.header)
	}
}
