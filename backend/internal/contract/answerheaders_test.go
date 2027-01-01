package contract

import "testing"

// headersOf is the headers of a response of an operation, with a reference to a shared response followed.
func headersOf(t *testing.T, doc *Document, response any) (headers map[string]any, ref string) {
	t.Helper()
	m, _ := response.(map[string]any)
	if ref, _ = m["$ref"].(string); ref != "" {
		target, err := doc.Resolve(ref)
		if err != nil {
			t.Fatal(err)
		}
		m, _ = target.(map[string]any)
	}
	headers, _ = m["headers"].(map[string]any)
	return headers, ref
}

// [REQ-1523]
// The headers a caller acts on are in the contract: a replayed answer, the limit headers of a refusal for too many requests or a busy server, and the
// address of a run that was asked to cancel, confirm or discard. The keys of a refusal that name what holds a proposal are declared too.
func TestTheAnswerHeadersAndTheKeysOfARefusalAreDeclared(t *testing.T) {
	doc := loadDoc(t)
	replayed, limited := 0, 0
	for _, o := range doc.Operations() {
		op, _ := doc.operation(o.Method, o.Path)
		responses, _ := op["responses"].(map[string]any)
		for status, response := range responses {
			headers, ref := headersOf(t, doc, response)
			if status == "429" || status == "503" && ref != "#/components/responses/IngestUnavailable" {
				limited++
				if headers["Retry-After"] == nil || headers["RateLimit"] == nil {
					t.Errorf("%s %s %s: no Retry-After and RateLimit: %v", o.Method, o.Path, status, headers)
				}
			}
			if headers["Idempotent-Replayed"] != nil {
				replayed++
			}
		}
	}
	if replayed == 0 || limited == 0 {
		t.Fatalf("%d answers say they were replayed and %d say the limit", replayed, limited)
	}
	for _, action := range []string{"cancel", "confirm", "discard"} {
		op, ok := doc.operation("POST", "/v1/sync-runs/{run_id}:"+action)
		if !ok {
			t.Fatalf("no route to %s a run", action)
		}
		headers, _ := headersOf(t, doc, op["responses"].(map[string]any)["202"])
		if headers["Location"] == nil || headers["Idempotent-Replayed"] == nil {
			t.Errorf("%s: the 202 has no Location or does not say a replay: %v", action, headers)
		}
	}
	raw, ok := doc.Schema("Problem")
	if !ok {
		t.Fatal("the contract has no Problem schema")
	}
	params := raw.(map[string]any)["properties"].(map[string]any)["params"].(map[string]any)["properties"].(map[string]any)
	for _, key := range []string{"blockers", "conflicts", "problems"} {
		if params[key] == nil {
			t.Errorf("Problem.params does not declare %s", key)
		}
	}
}
