package contract

import (
	"strings"
	"testing"
)

// [REQ-1325] [REQ-1326] [REQ-1327]
// One way to change what others may change too (ADR-0225): every PUT, PATCH and DELETE of the contract, and each of the actions that change a resource that has a
// state of its own (the table below), takes If-Match and says 412 and 428, and the answer that reads the resource gives its ETag. A change that is added without
// this fails here; a resource that is meant to be left out is named in the exemptions with the reason.
func TestEveryChangeOfAResourceNamesTheTagItWasReadWith(t *testing.T) {
	root := rawRoot(t)
	paths := root["paths"].(map[string]any)
	op := func(path, method string) map[string]any {
		item, ok := paths[path].(map[string]any)
		if !ok {
			t.Fatalf("the contract has no path %s", path)
		}
		o, ok := item[method].(map[string]any)
		if !ok {
			t.Fatalf("the contract has no %s %s", method, path)
		}
		return o
	}
	takesIfMatch := func(o map[string]any) bool {
		params, _ := o["parameters"].([]any)
		for _, p := range params {
			m := p.(map[string]any)
			if ref, _ := m["$ref"].(string); strings.HasSuffix(ref, "/IfMatch") || m["name"] == "If-Match" {
				return true
			}
		}
		return false
	}
	check := func(label string, o map[string]any) {
		t.Helper()
		resp := o["responses"].(map[string]any)
		if !takesIfMatch(o) || resp["412"] == nil || resp["428"] == nil {
			t.Errorf("%s: it must take If-Match and say 412 and 428 (ADR-0225)", label)
		}
	}
	for path, item := range paths {
		for _, method := range []string{"put", "patch", "delete"} {
			if o, ok := item.(map[string]any)[method].(map[string]any); ok {
				check(strings.ToUpper(method)+" "+path, o)
			}
		}
	}
	// the actions that change a resource, with the answer that reads it and gives its tag
	actions := []struct{ method, path, read string }{
		{"post", "/v1/secrets/{secret_id}/versions", "/v1/secrets/{secret_id}"},
		{"post", "/v1/secrets/{secret_id}/versions/{version}:retire", "/v1/secrets/{secret_id}"},
		{"post", "/v1/grants/{grant_id}:revoke", "/v1/grants/{grant_id}"},
		{"post", "/v1/alerts/{alert_id}:acknowledge", "/v1/alerts/{alert_id}"},
		{"post", "/v1/alerts/{alert_id}:silence", "/v1/alerts/{alert_id}"},
		{"post", "/v1/alerts/{alert_id}:unsilence", "/v1/alerts/{alert_id}"},
	}
	for _, a := range actions {
		check(strings.ToUpper(a.method)+" "+a.path, op(a.path, a.method))
		ok := op(a.read, "get")["responses"].(map[string]any)["200"].(map[string]any)
		if h, _ := ok["headers"].(map[string]any); h["ETag"] == nil {
			t.Errorf("GET %s: its answer must give the ETag that %s names", a.read, a.path)
		}
	}
	for _, path := range []string{"/v1/graph-stores/{store_id}", "/v1/saved-queries/{query_id}", "/v1/secrets/{secret_id}", "/v1/kgs/{kg}"} {
		ok := op(path, "get")["responses"].(map[string]any)["200"].(map[string]any)
		if h, _ := ok["headers"].(map[string]any); h["ETag"] == nil {
			t.Errorf("GET %s: its answer must give the ETag", path)
		}
	}
}
