package httpapi_test

import (
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// The answer of a saved query that runs and of a free-form query is the same one (ADR-0253 decision 5): rows in data, and meta with the columns, the point of
// the KG the rows were read at (as_of) and result_complete with the cursor of the next page. Every name here starts with rcs.

func keysOf(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// [REQ-1868] [REQ-1869]
func TestRcsASavedQueryAndAFreeQueryAnswerWithTheSameMetaAndPageTheSameWay(t *testing.T) {
	f := qrNew()
	e := qrServer(t, f, access.SubjectPerson, nil, access.RoleEditor, access.RoleOperator)
	if r := qrSend(e, http.MethodPost, "/v1/saved-queries", qrDef, "Idempotency-Key", "key-rcs-0001"); r.status != http.StatusCreated {
		t.Fatalf("a save: %d %s", r.status, r.body)
	}
	saved := qrSend(e, http.MethodPost, "/v1/kgs/main/saved-queries/servers-in-rack:run", `{"params":{"rack_name":"rack-a-01"},"limit":1}`)
	free := qrSend(e, http.MethodPost, "/v1/kgs/main/queries:run", `{"sql":"SELECT serial FROM machine","limit":1}`)
	e.irFits("POST", "/v1/kgs/{kg}/saved-queries/{query_id}:run", saved)
	e.irFits("POST", "/v1/kgs/{kg}/queries:run", free)
	var metas [2]map[string]any
	for i, r := range []reply{saved, free} {
		if r.status != http.StatusOK {
			t.Fatalf("a run: %d %s", r.status, r.body)
		}
		body := r.json(t)
		if rows, ok := body["data"].([]any); !ok || len(rows) != 1 {
			t.Fatalf("the rows are the data, a page of one: %s", r.body)
		}
		metas[i], _ = body["meta"].(map[string]any)
	}
	for _, key := range []string{"as_of", "result_complete", "columns", "elapsed_ms", "trace_id"} {
		if metas[0][key] == nil || metas[1][key] == nil {
			t.Errorf("meta.%s is not in both answers: %v %v", key, metas[0][key], metas[1][key])
		}
	}
	if !reflect.DeepEqual(keysOf(metas[0]["as_of"].(map[string]any)), keysOf(metas[1]["as_of"].(map[string]any))) ||
		!reflect.DeepEqual(keysOf(metas[0]["result_complete"].(map[string]any)), keysOf(metas[1]["result_complete"].(map[string]any))) {
		t.Errorf("the shape of as_of and result_complete is not the same:\n%v\n%v", metas[0], metas[1])
	}
	// the next page is asked with the cursor, by either route, and ends
	for _, c := range []struct{ target, body string }{
		{"/v1/kgs/main/saved-queries/servers-in-rack:run", `{"params":{"rack_name":"rack-a-01"},"limit":1,"cursor":%s}`},
		{"/v1/kgs/main/queries:run", `{"sql":"SELECT serial FROM machine","limit":1,"cursor":%s}`},
	} {
		first := qrSend(e, http.MethodPost, c.target, replaceCursor(c.body, ""))
		rc := first.json(t)["meta"].(map[string]any)["result_complete"].(map[string]any)
		cursor, _ := rc["next_cursor"].(string)
		if rc["has_more"] != true || cursor == "" {
			t.Fatalf("%s: the first page tells there is more: %v", c.target, rc)
		}
		second := qrSend(e, http.MethodPost, c.target, replaceCursor(c.body, cursor))
		rc2 := second.json(t)["meta"].(map[string]any)["result_complete"].(map[string]any)
		if second.status != http.StatusOK || rc2["has_more"] != false || rc2["next_cursor"] != nil {
			t.Errorf("%s: the second page is the last: %d %v", c.target, second.status, rc2)
		}
		if bad := qrSend(e, http.MethodPost, c.target, replaceCursor(c.body, "not-a-cursor")); bad.status != http.StatusBadRequest || bad.code(t) != "invalid_input.cursor_invalid" {
			t.Errorf("%s: a cursor that is none: %d %s", c.target, bad.status, bad.body)
		}
	}
}

// replaceCursor puts the cursor (a text, or none) into the body.
func replaceCursor(body, cursor string) string {
	out := quote(cursor)
	if cursor == "" {
		out = "null"
	}
	return strings.Replace(body, "%s", out, 1)
}
