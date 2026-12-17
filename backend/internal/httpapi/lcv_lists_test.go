package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The conventions every list shares (ADR-0223): has_more, total on request, sort, fields, the tag of the body. Every helper starts with lcv.

// lcvMeta is result_complete of an answer.
func lcvMeta(body map[string]any) map[string]any {
	meta, _ := body["meta"].(map[string]any)
	out, _ := meta["result_complete"].(map[string]any)
	return out
}

// lcvIDs is the field of each item of the data of an answer.
func lcvIDs(body map[string]any, field string) []string {
	var out []string
	items, _ := body["data"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		out = append(out, lcvText(m[field]))
	}
	return out
}

func lcvText(v any) string {
	if f, ok := v.(float64); ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	s, _ := v.(string)
	return s
}

// lcvGet sends a GET as the token, with the headers given, and holds the answer to the contract when the template is given.
func lcvGet(e *irEnv, template, target string, headers ...string) (reply, map[string]any) {
	e.t.Helper()
	r := e.send(sample{method: http.MethodGet, target: target}, true, headers...)
	// an item cut to the fields asked for does not hold the properties the schema requires: only whole items are held to the contract
	if template != "" && r.status == http.StatusOK && !strings.Contains(target, "fields=") {
		e.irFits(http.MethodGet, template, r)
	}
	var body map[string]any
	_ = json.Unmarshal(r.body, &body)
	return r, unwrapError(body)
}

// lcvPages reads every page of a list by its cursor and gives the field of each item, in order, and the number of pages.
func lcvPages(e *irEnv, template, target, field string) ([]string, int) {
	e.t.Helper()
	var all []string
	sep := "&"
	if !strings.Contains(target, "?") {
		sep = "?"
	}
	next := target
	for pages := 1; ; pages++ {
		_, body := lcvGet(e, template, next)
		all = append(all, lcvIDs(body, field)...)
		rc := lcvMeta(body)
		cursor, _ := rc["next_cursor"].(string)
		if (cursor != "") != (rc["has_more"] == true) {
			e.t.Fatalf("%s: has_more %v and next_cursor %q do not go together", next, rc["has_more"], cursor)
		}
		if cursor == "" {
			return all, pages
		}
		if pages > 50 {
			e.t.Fatal("the pages do not end")
		}
		next = target + sep + "cursor=" + url.QueryEscape(cursor)
	}
}

func lcvRuns() *irFake {
	f := irNewFake()
	f.sources = irSources()
	stages := []string{"succeeded", "failed", "succeeded", "receiving", "succeeded", "failed", "succeeded"}
	for i, st := range stages {
		src := "src_inventory"
		if i%3 == 2 {
			src = "src_billing"
		}
		f.irPut(irRun(int64(i+1), src, st))
	}
	return f
}

// [REQ-1301] [REQ-1300]
func TestLcvTheRunsComeNewestFirstAndHaveNoCursorOnTheirLastFullPage(t *testing.T) {
	e := irServer(t, lcvRuns(), access.RoleViewer)
	const list = "/v1/sync-runs"
	_, whole := lcvGet(e, list, list+"?limit=7")
	rc := lcvMeta(whole)
	if got := strings.Join(lcvIDs(whole, "id"), ","); got != "R-000007,R-000006,R-000005,R-000004,R-000003,R-000002,R-000001" {
		t.Fatalf("newest first: %s", got)
	}
	if rc["next_cursor"] != nil || rc["has_more"] != false || rc["total"] != nil {
		t.Errorf("a page that holds all of them has no cursor and, unasked, no total: %v", rc)
	}
	got, pages := lcvPages(e, list, list+"?limit=3", "id")
	if strings.Join(got, ",") != "R-000007,R-000006,R-000005,R-000004,R-000003,R-000002,R-000001" || pages != 3 {
		t.Errorf("by threes: %v in %d pages", got, pages)
	}
	if r, body := lcvGet(e, list, list+"?limit=1000"); r.status != 200 || len(lcvIDs(body, "id")) != 7 {
		t.Errorf("the cap of a page is the one of the other lists: %d", r.status)
	}
	_, counted := lcvGet(e, list, list+"?limit=2&total=true")
	if lcvMeta(counted)["total"] != float64(7) || lcvMeta(counted)["has_more"] != true {
		t.Errorf("total=true: %v", lcvMeta(counted))
	}
	_, failed := lcvGet(e, list, list+"?filter[stage][equals]=failed&total=true")
	if lcvMeta(failed)["total"] != float64(2) {
		t.Errorf("the total follows the filter: %v", lcvMeta(failed))
	}
}

// [REQ-1301]
func TestLcvTheRunsAreSortedAndSelectedAndTheCursorKeepsTheOrder(t *testing.T) {
	e := irServer(t, lcvRuns(), access.RoleViewer)
	const list = "/v1/sync-runs"
	_, oldest := lcvGet(e, list, list+"?sort=id&limit=3")
	if got := strings.Join(lcvIDs(oldest, "id"), ","); got != "R-000001,R-000002,R-000003" || lcvMeta(oldest)["total"] != float64(7) || lcvMeta(oldest)["has_more"] != true {
		t.Fatalf("oldest first: %s %v", got, lcvMeta(oldest))
	}
	got, pages := lcvPages(e, list, list+"?sort=id&limit=3", "id")
	if strings.Join(got, ",") != "R-000001,R-000002,R-000003,R-000004,R-000005,R-000006,R-000007" || pages != 3 {
		t.Errorf("the pages of a sorted list: %v in %d", got, pages)
	}
	got, _ = lcvPages(e, list, list+"?sort=stage,-id&limit=2", "id")
	if strings.Join(got, ",") != "R-000006,R-000002,R-000004,R-000007,R-000005,R-000003,R-000001" {
		t.Errorf("by stage and then newest first: %v", got)
	}
	_, picked := lcvGet(e, list, list+"?fields=id,stage&limit=1")
	item := picked["data"].([]any)[0].(map[string]any)
	if len(item) != 2 || item["id"] != "R-000007" || item["stage"] != "succeeded" {
		t.Errorf("fields: %v", item)
	}
	for target, code := range map[string]string{
		list + "?sort=colour":  "invalid_input.sort_field_unknown",
		list + "?fields=nope":  "invalid_input.fields_unknown",
		list + "?total=maybe":  "invalid_input.param_invalid",
		list + "?limit=1001":   "invalid_input.limit_invalid",
		list + "?cursor=wrong": "invalid_input.cursor_invalid",
	} {
		if r, body := lcvGet(e, "", target); body["code"] != code {
			t.Errorf("%s: %d %s", target, r.status, r.body)
		}
	}
	// the cursor of one sort is not taken by another
	cursor := lcvMeta(oldest)["next_cursor"].(string)
	if _, body := lcvGet(e, "", list+"?sort=-id&limit=3&cursor="+url.QueryEscape(cursor)); body["code"] != "invalid_input.cursor_invalid" {
		t.Errorf("the cursor of another sort: %v", body)
	}
	// the cursor of one filter is not taken by another, though the service applies the filters itself
	_, filtered := lcvGet(e, list, list+"?filter[stage][equals]=succeeded&limit=1")
	if next, _ := lcvMeta(filtered)["next_cursor"].(string); next != "" {
		if _, body := lcvGet(e, "", list+"?filter[stage][equals]=failed&limit=1&cursor="+url.QueryEscape(next)); body["code"] != "invalid_input.cursor_invalid" {
			t.Errorf("the cursor of another filter: %v", body)
		}
	} else {
		t.Errorf("a first page of the runs that succeeded has no cursor: %v", lcvMeta(filtered))
	}
}

// [REQ-1302]
func TestLcvAListAnswersWithTheTagOfItsBodyAndNotModifiedForTheSameTag(t *testing.T) {
	e := irServer(t, lcvRuns(), access.RoleViewer)
	for _, list := range []string{"/v1/sync-runs", "/v1/sources"} {
		r, _ := lcvGet(e, list, list)
		tag := r.header.Get("ETag")
		if tag == "" || r.header.Get("Cache-Control") != "private, no-cache" {
			t.Fatalf("%s: tag %q, %q", list, tag, r.header.Get("Cache-Control"))
		}
		if again, _ := lcvGet(e, "", list, "If-None-Match", tag); again.status != http.StatusNotModified || len(again.body) != 0 {
			t.Errorf("%s: the same tag answers %d", list, again.status)
		}
		if other, _ := lcvGet(e, "", list+"?limit=1", "If-None-Match", tag); other.status != http.StatusOK {
			t.Errorf("%s: another page is not 304: %d", list, other.status)
		}
	}
}

// [REQ-1301] [REQ-1300]
func TestLcvTheRecordProblemsAreSortedSelectedAndCountedOnAnyPage(t *testing.T) {
	e := cfvServer(t, cfvNewFake(cfvProblems), nil, access.RoleViewer)
	base := "/v1/kgs/main/sources/src_inventory/record-problems"
	_, byKind := cfvList(e, base+"?sort=kind,-key&limit=10")
	if got := lcvIDs(byKind, "kind"); strings.Join(got, ",") != "duplicate_key,invalid_value,missing_identity,source_conflict,source_conflict,source_conflict" {
		t.Fatalf("by kind: %v", got)
	}
	got, pages := lcvPages(e, cfvRoute, base+"?sort=-kind,key&limit=4", "kind")
	if len(got) != 6 || got[0] != "source_conflict" || got[5] != "duplicate_key" || pages != 2 {
		t.Errorf("a sorted list by pages: %v in %d", got, pages)
	}
	if _, second := cfvList(e, base+"?limit=2"); second != nil {
		cursor := cfvMeta(second)["next_cursor"].(string)
		_, later := cfvList(e, base+"?limit=2&cursor="+url.QueryEscape(cursor))
		if cfvMeta(later)["total"] != nil {
			t.Errorf("a later page is not counted unless asked: %v", cfvMeta(later))
		}
		_, counted := cfvList(e, base+"?limit=2&total=true&cursor="+url.QueryEscape(cursor))
		if cfvMeta(counted)["total"] != float64(6) {
			t.Errorf("total=true on a later page: %v", cfvMeta(counted))
		}
	}
	_, picked := lcvGet(e, cfvRoute, base+"?fields=kind,key&limit=1")
	if item := picked["data"].([]any)[0].(map[string]any); len(item) != 2 {
		t.Errorf("fields: %v", item)
	}
	for target, code := range map[string]string{base + "?sort=reason": "invalid_input.sort_field_unknown", base + "?fields=colour": "invalid_input.fields_unknown"} {
		if _, body := lcvGet(e, "", target); body["code"] != code {
			t.Errorf("%s: %v", target, body)
		}
	}
}

// [REQ-1301] [REQ-1302] [REQ-1303]
func TestLcvAProposalOfTheListSaysItsRiskAndTheListIsSortedSelectedAndTagged(t *testing.T) {
	e := fpcEnv(t)
	_, first, _, _ := e.open("ed1", "risky-one", dfcPut("note", "one"))
	e.review("ed1", first)
	_, second, _, _ := e.open("ed1", "risky-two", dfcPut("note", "two"))
	st, out := e.call("ed1", "GET", "/v1/proposals?total=true", "/v1/proposals", "")
	items, _ := out["data"].([]any)
	if st != 200 || len(items) != 2 || lcvMeta(out)["total"] != float64(2) || lcvMeta(out)["has_more"] != false {
		t.Fatalf("the list: %d %v", st, out)
	}
	for _, it := range items {
		p := it.(map[string]any)
		if p["risk_grade"] != "R3" || p["approvals_needed"] != float64(2) || p["approvals_given"] != float64(0) {
			t.Errorf("the risk of %v: %v", p["proposal_id"], p)
		}
	}
	_, onlyR3 := e.call("ed1", "GET", "/v1/proposals?filter[risk_grade][equals]=R3", "/v1/proposals", "")
	_, onlyR0 := e.call("ed1", "GET", "/v1/proposals?filter[risk_grade][in]=R0,R1", "/v1/proposals", "")
	if len(onlyR3["data"].([]any)) != 2 || len(onlyR0["data"].([]any)) != 0 {
		t.Errorf("the filter by grade: %v %v", onlyR3["data"], onlyR0["data"])
	}
	_, byState := e.call("ed1", "GET", "/v1/proposals?sort=state,created_at&fields=proposal_id,state", "", "")
	if got := lcvIDs(byState, "proposal_id"); len(got) != 2 || got[0] != second || got[1] != first {
		t.Errorf("sorted by state (draft before in_review): %v", got)
	}
	if one := byState["data"].([]any)[0].(map[string]any); len(one) != 2 {
		t.Errorf("fields keep what they name: %v", one)
	}
	_, newest := e.call("ed1", "GET", "/v1/proposals?sort=-created_at&limit=1", "/v1/proposals", "")
	if lcvMeta(newest)["has_more"] != true || lcvMeta(newest)["next_cursor"] == nil {
		t.Errorf("a page of one: %v", lcvMeta(newest))
	}
	if st, body := e.call("ed1", "GET", "/v1/proposals?sort=title", "", ""); st != 400 || body["code"] != "invalid_input.sort_field_unknown" {
		t.Errorf("a sort that is not declared: %d %v", st, body)
	}
	// the tag of the body: the same list has the same tag, and a change of a proposal changes it
	tag := func() (string, int) {
		req := httptest.NewRequest(http.MethodGet, "/v1/proposals", nil)
		req.Header.Set("Authorization", "Bearer ed1")
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		return rec.Header().Get("ETag"), rec.Code
	}
	before, _ := tag()
	if again, _ := tag(); before == "" || again != before {
		t.Fatalf("tag %q then %q", before, again)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/proposals", nil)
	req.Header.Set("Authorization", "Bearer ed1")
	req.Header.Set("If-None-Match", before)
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Errorf("the same tag: %d", rec.Code)
	}
	e.review("ed1", second)
	if after, _ := tag(); after == before {
		t.Error("the tag does not change when a proposal does")
	}
}

// [REQ-1303] A merged or closed proposal has no risk, and a list that selects fields without the risk does not ask for the dry run.
func TestLcvTheDryRunIsAskedOnlyForTheProposalsOfAPageThatWantsTheRisk(t *testing.T) {
	var asked int
	e := dfcNew(t, false, func(ch *httpapi.DefinitionChanges) {
		ch.Assess = func(_ context.Context, entries []definitions.BranchEntry) (proposalcheck.Risk, error) {
			asked++
			return proposalcheck.Assess(proposalcheck.Input{Entries: entries}), nil
		}
	})
	_, p1, _, _ := e.open("ed1", "one", dfcPut("note", "one"))
	_, p2, _, _ := e.open("ed1", "two", dfcPut("note", "two"))
	_ = p2
	asked = 0
	e.call("ed1", "GET", "/v1/proposals?fields=proposal_id,title", "", "")
	if asked != 0 {
		t.Errorf("fields without the risk asked the dry run %d times", asked)
	}
	e.call("ed1", "GET", "/v1/proposals?sort=-created_at&limit=1", "/v1/proposals", "")
	if asked != 1 {
		t.Errorf("a page of one asked the dry run %d times", asked)
	}
	if st, out := e.call("ed1", "POST", "/v1/proposals/"+p1+":close", dfcAction+"close", `{"close_reason":"abandoned"}`); st != 200 {
		t.Fatalf("close: %d %v", st, out)
	}
	_, list := e.call("ed1", "GET", "/v1/proposals", "/v1/proposals", "")
	for _, it := range list["data"].([]any) {
		p := it.(map[string]any)
		if p["proposal_id"] == p1 && (p["risk_grade"] != nil || p["approvals_needed"] != nil) {
			t.Errorf("a closed proposal has no risk: %v", p)
		}
	}
}

// [REQ-1301] [REQ-1302] The branches are sorted by name and selected, and the list has its tag.
func TestLcvTheBranchesAreSortedByNameAndSelected(t *testing.T) {
	e := fpcEnv(t)
	e.open("ed1", "b-second", dfcPut("note", "one"))
	e.open("ed1", "a-first", dfcPut("note", "two"))
	_, out := e.call("ed1", "GET", "/v1/branches?sort=name&fields=name,state", "", "")
	if got := lcvIDs(out, "name"); strings.Join(got, ",") != "a-first,b-second" {
		t.Errorf("by name: %v", got)
	}
	if one := out["data"].([]any)[0].(map[string]any); len(one) != 2 {
		t.Errorf("fields: %v", one)
	}
	_, desc := e.call("ed1", "GET", "/v1/branches?sort=-name&limit=1", "/v1/branches", "")
	if lcvIDs(desc, "name")[0] != "b-second" || lcvMeta(desc)["has_more"] != true {
		t.Errorf("descending: %v %v", desc["data"], lcvMeta(desc))
	}
	if st, body := e.call("ed1", "GET", "/v1/branches?fields=colour", "", ""); st != 400 || body["code"] != "invalid_input.fields_unknown" {
		t.Errorf("a field that is not there: %d %v", st, body)
	}
}

// [REQ-1301] [REQ-1300] The sealed versions can be read newest first, and the KGs sorted by name; both can be cut to fields and have has_more.
func TestLcvTheVersionsAndTheKGsAreSortedSelectedAndHaveHasMore(t *testing.T) {
	w := newVersionWorld(t)
	read := func(target, template string) map[string]any {
		t.Helper()
		r := w.get(target)
		if r.status != 200 {
			t.Fatalf("%s: %d %s", target, r.status, r.body)
		}
		if template != "" {
			if err := contractValidator(t).ValidateResponse("GET", template, r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
				t.Fatalf("%s: %v", target, err)
			}
		}
		return r.json(t)
	}
	const list = "/v1/kgs/{kg}/graph-versions"
	oldest := lcvIDs(read("/v1/kgs/main/graph-versions", list), "no")
	newest := lcvIDs(read("/v1/kgs/main/graph-versions?sort=-no", list), "no")
	if len(oldest) != 2 || oldest[0] != "1" || newest[0] != oldest[1] || newest[1] != oldest[0] {
		t.Errorf("oldest %v, newest %v", oldest, newest)
	}
	page := read("/v1/kgs/main/graph-versions?sort=-created_at,-no&limit=1", list)
	if lcvMeta(page)["has_more"] != true || lcvMeta(page)["next_cursor"] == nil || lcvMeta(page)["total"] != float64(2) {
		t.Errorf("a page of one: %v", lcvMeta(page))
	}
	cut := read("/v1/kgs/main/graph-versions?fields=no,seal_kind", "")
	if one := cut["data"].([]any)[0].(map[string]any); len(one) != 2 {
		t.Errorf("fields: %v", one)
	}
	for target, code := range map[string]string{
		"/v1/kgs/main/graph-versions?sort=colour":   "invalid_input.sort_field_unknown",
		"/v1/kgs/main/graph-versions?fields=colour": "invalid_input.fields_unknown",
		"/v1/kgs?sort=colour":                       "invalid_input.sort_field_unknown",
		"/v1/kgs?fields=colour":                     "invalid_input.fields_unknown",
	} {
		if r := w.get(target); r.status != 400 || r.code(t) != code {
			t.Errorf("%s: %d %s", target, r.status, r.body)
		}
	}
	kgs := read("/v1/kgs?sort=-name&fields=name,id", "")
	if got := kgs["data"].([]any); len(got) == 0 || len(got[0].(map[string]any)) != 2 || lcvMeta(kgs)["has_more"] != false {
		t.Errorf("the KGs: %v %v", kgs["data"], lcvMeta(kgs))
	}
}

// [REQ-1307] A timeline page that is full and has nothing after it has no cursor; a page with a run after it has one, and no list of the feeds counts.
func TestLcvTheTimelineAndTheEventsSayWhetherMoreFollowWithoutATotal(t *testing.T) {
	f := irNewFake()
	f.sources = irSources()
	f.irPut(irRun(7, "src_inventory", "succeeded"))
	f.irPut(irRun(8, "src_inventory", "failed"))
	f.irPut(irRun(9, "src_inventory", "succeeded"))
	e := irServer(t, f, access.RoleViewer)
	const tl = "/v1/resources/source/src_inventory/timeline"
	const tpl = "/v1/resources/{resource_kind}/{resource_id}/timeline"
	_, whole := lcvGet(e, tpl, tl+"?limit=3")
	rc := lcvMeta(whole)
	if len(whole["data"].([]any)) != 3 || rc["has_more"] != false || rc["next_cursor"] != nil || rc["total"] != nil {
		t.Errorf("all three on a page of three: %v", rc)
	}
	_, two := lcvGet(e, tpl, tl+"?limit=2")
	if lcvMeta(two)["has_more"] != true || lcvMeta(two)["next_cursor"] == nil || len(two["data"].([]any)) != 2 {
		t.Errorf("a page of two: %v", lcvMeta(two))
	}
	got, pages := lcvPages(e, tpl, tl+"?limit=2", "event_kind")
	if len(got) != 3 || pages != 2 {
		t.Errorf("by twos: %v in %d pages", got, pages)
	}

	r := newEvRig(t, nil)
	a, b, c := r.run(events.KindRunAwaiting, 1, "src_a"), r.run(events.KindRunSucceeded, 1, "src_a"), r.run(events.KindRunFailed, 2, "src_b")
	_, all := r.page("/v1/events")
	if m := complete(all["meta"].(map[string]any)); m["has_more"] != false || m["total"] != nil || strings.Join(idsOf(t, all), ",") != a.ID+","+b.ID+","+c.ID {
		t.Errorf("all the events: %v", m)
	}
	_, paged := r.page("/v1/events?limit=2")
	if m := complete(paged["meta"].(map[string]any)); m["has_more"] != true || m["truncated"] != true || m["reason"] != "more_events" {
		t.Errorf("a page of two: %v", m)
	}
}
