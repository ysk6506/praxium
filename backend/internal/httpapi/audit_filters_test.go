package httpapi_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// auditActions reads the action and the actor of the lines an answer of the list gives, in the order it gives them.
func auditActions(out map[string]any) []string {
	var got []string
	items, _ := out["data"].([]any)
	for _, it := range items {
		got = append(got, fmt.Sprint(it.(map[string]any)["action"], "/", it.(map[string]any)["actor"]))
	}
	return got
}

// [REQ-1321]
// The audit record is asked for a period, by the action or the beginning of one, by who did it and by what it was about, and sorted by any of its columns; what
// the record is asked for is what it gives, so a period far back is found among more lines than one read takes.
func TestAuditRecordIsFilteredByPeriodActionActorAndTarget(t *testing.T) {
	e := grNew(t, nil)
	ctx := context.Background()
	day := func(d, h int) time.Time { return time.Date(2030, 3, d, h, 0, 0, 0, time.UTC) }
	for _, l := range []struct {
		at                                         time.Time
		action, actor, targetKind, targetID, outco string
	}{
		{day(1, 9), "grant_created", "ada", "grant", "g1", access.OutcomeOK},
		{day(2, 10), "grant_revoked", "bo", "grant", "g1", access.OutcomeOK},
		{day(3, 11), "secret_opened", "ada", "secret", "s1", access.OutcomeAllowed},
		{day(4, 12), "query_audit", "cy", "saved_query", "q1", access.OutcomeRefused},
	} {
		if err := e.audit.Append(ctx, access.AuditEntry{At: l.at, Actor: l.actor, Action: l.action, TargetKind: l.targetKind, TargetID: l.targetID, Outcome: l.outco}); err != nil {
			t.Fatal(err)
		}
	}
	get := func(query string) (int, map[string]any) {
		return e.call("auditor", "GET", "/v1/audit-records?"+query, "/v1/audit-records", "")
	}
	want := func(name, query string, expect ...string) {
		t.Helper()
		st, out := get(query)
		if got := auditActions(out); st != 200 || fmt.Sprint(got) != fmt.Sprint(expect) {
			t.Errorf("%s: %d %v %v, want %v", name, st, got, out["params"], expect)
		}
	}
	want("a period: the first moment is in and the last is out", "filter[at][range]=2030-03-02T10:00:00Z..2030-03-04T12:00:00Z&sort=at", "grant_revoked/bo", "secret_opened/ada")
	want("a period with no end", "filter[at][range]=2030-03-03T00:00:00Z..&sort=at", "secret_opened/ada", "query_audit/cy")
	want("a period with no start", "filter[at][range]=..2030-03-02T00:00:00Z", "grant_created/ada")
	want("a period given with an offset", "filter[at][range]=2030-03-02T19%3A00%3A00%2B09%3A00..2030-03-02T20%3A00%3A00%2B09%3A00", "grant_revoked/bo")
	want("a day by its prefix", "filter[at][prefix]=2030-03-03", "secret_opened/ada")
	want("the beginning of an action", "filter[action][prefix]=grant_&sort=at", "grant_created/ada", "grant_revoked/bo")
	want("the beginning of an action and a period", "filter[action][prefix]=grant_&filter[at][range]=2030-03-02T00:00:00Z..", "grant_revoked/bo")
	want("an action that is not the beginning of one", "filter[action][prefix]=rant_")
	want("the actions of a list", "filter[action][in]=secret_opened,query_audit&sort=at", "secret_opened/ada", "query_audit/cy")
	want("who did it", "filter[actor][equals]=ada&sort=at", "grant_created/ada", "secret_opened/ada")
	want("who did it, from a list", "filter[actor][in]=bo,cy&sort=-at", "query_audit/cy", "grant_revoked/bo")
	want("what it was about, by kind and id", "filter[target_kind][equals]=grant&filter[target_id][equals]=g1&sort=-at", "grant_revoked/bo", "grant_created/ada")
	want("by the outcome", "filter[outcome][in]=refused,allowed&sort=at", "secret_opened/ada", "query_audit/cy")
	want("sorted by the action", "sort=action", "grant_created/ada", "grant_revoked/bo", "query_audit/cy", "secret_opened/ada")
	want("sorted by the actor, and the newest first among the same actor", "sort=actor,-at", "secret_opened/ada", "grant_created/ada", "grant_revoked/bo", "query_audit/cy")
	for _, bad := range []string{"filter[at][range]=yesterday..today", "filter[at][range]=2030-03-01T00:00:00Z", "filter[action][range]=a..b", "filter[at][equals]=2030-03-01", "sort=detail"} {
		if st, _ := get(bad); st != 400 {
			t.Errorf("%s: %d, want 400", bad, st)
		}
	}
}

// [REQ-1321]
// A period is read by what the record is asked, not out of the newest lines: lines that are older than a whole read of newer ones are found, and a read that
// had to stop at its limit says so.
func TestAuditPeriodIsFoundBeyondTheNewestLines(t *testing.T) {
	e := grNew(t, nil)
	ctx := context.Background()
	old := time.Date(2029, 6, 1, 0, 0, 0, 0, time.UTC)
	for i := range 2 {
		if err := e.audit.Append(ctx, access.AuditEntry{At: old.Add(time.Duration(i) * time.Hour), Actor: "ada", Action: "grant_created", Outcome: access.OutcomeOK}); err != nil {
			t.Fatal(err)
		}
	}
	recent := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 5200 {
		if err := e.audit.Append(ctx, access.AuditEntry{At: recent.Add(time.Duration(i) * time.Second), Actor: "bo", Action: "secret_opened", Outcome: access.OutcomeAllowed}); err != nil {
			t.Fatal(err)
		}
	}
	st, out := e.call("auditor", "GET", "/v1/audit-records?filter[at][range]=2029-06-01T00:00:00Z..2029-07-01T00:00:00Z", "/v1/audit-records", "")
	rc := out["meta"].(map[string]any)["result_complete"].(map[string]any)
	if items, _ := out["data"].([]any); st != 200 || len(items) != 2 || rc["truncated"] != false {
		t.Fatalf("the old period: %d %v", st, out)
	}
	st, out = e.call("auditor", "GET", "/v1/audit-records?filter[actor][equals]=ada", "/v1/audit-records", "")
	if items, _ := out["data"].([]any); st != 200 || len(items) != 2 {
		t.Fatalf("the old actor: %d %v", st, out)
	}
	st, out = e.call("auditor", "GET", "/v1/audit-records?limit=1", "/v1/audit-records", "")
	rc = out["meta"].(map[string]any)["result_complete"].(map[string]any)
	if st != 200 || rc["truncated"] != true || rc["reason"] != "read_cap" {
		t.Fatalf("a read that reached its limit says so: %d %v", st, rc)
	}
}
