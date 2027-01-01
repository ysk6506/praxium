package contract

import (
	"os"
	"strings"
	"testing"
)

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

// [REQ-1511]
// The four values that keep one change from writing over another are explained in one table of section 3-6 of rest-api.md.
func TestTheFourConcurrencyValuesAreInOneTableOfTheRESTDocument(t *testing.T) {
	data, err := os.ReadFile("../../../docs/design-docs/rest-api.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(data), "\n### 3-6.")
	if !found {
		t.Fatal("rest-api.md has no section 3-6")
	}
	section, _, _ = strings.Cut(section, "\n### ")
	var tables [][]string
	inTable := false
	for _, line := range strings.Split(section, "\n") {
		row := strings.HasPrefix(line, "|")
		if row && !inTable {
			tables = append(tables, nil)
		}
		if inTable = row; row {
			first, _, _ := strings.Cut(strings.TrimPrefix(line, "|"), "|")
			tables[len(tables)-1] = append(tables[len(tables)-1], strings.TrimSpace(first))
		}
	}
	if len(tables) != 1 || len(tables[0]) != 6 {
		t.Fatalf("section 3-6 has the tables %v, want one with a header and four values", tables)
	}
	for i, name := range []string{"`If-Match`", "`if_match`", "`expect_version`", "`content_hash`"} {
		if got := tables[0][i+2]; !strings.Contains(got, name) {
			t.Errorf("row %d of the table is %q, want %s", i+1, got, name)
		}
	}
}
