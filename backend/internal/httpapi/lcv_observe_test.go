package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The paging of the points of the metrics, and the tag and the hidden of the lists of the health (ADR-0223). Every helper starts with lcv.

// [REQ-1307] [REQ-1300]
func TestLcvThePointsOfTheMetricsComePageByPageWithACursor(t *testing.T) {
	w := obsWorld(t)
	const route = "/v1/metrics:query"
	ask := func(body string) (map[string]any, map[string]any) {
		t.Helper()
		r := w.post(route, body)
		if r.status != http.StatusOK {
			t.Fatalf("%s: %d %s", body, r.status, r.body)
		}
		out := r.json(t)
		if err := contractValidator(t).ValidateResponse("POST", route, r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
			t.Fatalf("%s: %v\n%s", body, err, r.body)
		}
		return out, out["meta"].(map[string]any)["result_complete"].(map[string]any)
	}
	whole, rc := ask(`{}`)
	all := whole["data"].([]any)
	if len(all) != 3 || rc["has_more"] != false || rc["next_cursor"] != nil || rc["total"] != nil || rc["returned"] != float64(3) {
		t.Fatalf("the whole: %d %v", len(all), rc)
	}
	key := func(p any) string {
		m := p.(map[string]any)
		return m["metric"].(string) + "@" + m["at"].(string)
	}
	var got []string
	body := `{"limit":1}`
	for pages := 1; ; pages++ {
		page, rc := ask(body)
		points := page["data"].([]any)
		got = append(got, key(points[0]))
		if rc["has_more"] != (rc["next_cursor"] != nil) || page["meta"].(map[string]any)["truncated"] != rc["has_more"] {
			t.Fatalf("has_more %v, next_cursor %v, truncated %v", rc["has_more"], rc["next_cursor"], page["meta"])
		}
		if rc["next_cursor"] == nil {
			if pages != 3 {
				t.Errorf("%d pages", pages)
			}
			break
		}
		next, _ := json.Marshal(map[string]any{"limit": 1, "cursor": rc["next_cursor"]})
		body = string(next)
		if pages > 5 {
			t.Fatal("the pages do not end")
		}
	}
	var want []string
	for _, p := range all {
		want = append(want, key(p))
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("by ones: %v\nwhole %v", got, want)
	}
	// the cursor is of the query it came from
	_, first := ask(`{"limit":1}`)
	cursor, _ := json.Marshal(first["next_cursor"])
	for _, other := range []string{`{"limit":2,"cursor":` + string(cursor) + `}`, `{"metrics":["records_received"],"limit":1,"cursor":` + string(cursor) + `}`, `{"cursor":"nonsense"}`} {
		if r := w.post(route, other); r.status != http.StatusBadRequest || r.code(t) != "invalid_input.cursor_invalid" {
			t.Errorf("%s: %d %s", other, r.status, r.body)
		}
	}
}

// [REQ-1302] [REQ-1300] The health list is tagged by its body, answers 304 to the same tag and says in meta.hidden whether something is hidden.
func TestLcvTheHealthListHasATagAndTheOneShapeOfWhatIsHidden(t *testing.T) {
	w := obsWorld(t)
	const target = "/v1/kgs/main/health"
	r := w.get(target)
	if r.status != http.StatusOK {
		t.Fatalf("%d %s", r.status, r.body)
	}
	meta := r.json(t)["meta"].(map[string]any)
	hidden, _ := meta["hidden"].(map[string]any)
	if hidden == nil || hidden["has_hidden"] != meta["some_hidden"] || hidden["has_hidden"] != false {
		t.Errorf("meta.hidden: %v (some_hidden %v)", meta["hidden"], meta["some_hidden"])
	}
	if err := contractValidator(t).ValidateResponse("GET", "/v1/kgs/{kg}/health", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Errorf("%v", err)
	}
	tag := r.header.Get("ETag")
	if tag == "" {
		t.Fatal("no tag")
	}
	if again := w.send(sample{method: http.MethodGet, target: target}, true, "If-None-Match", tag); again.status != http.StatusNotModified {
		t.Errorf("the same tag: %d", again.status)
	}
	if other := w.send(sample{method: http.MethodGet, target: target + "?filter[health_state][equals]=failing"}, true, "If-None-Match", tag); other.status != http.StatusOK {
		t.Errorf("another list under the tag: %d", other.status)
	}
}
