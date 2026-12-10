package access_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// [REQ-210] The record keeps no secret: keys that name one are dropped and token-like text is cut out, at any depth, and the caller's map is not changed.
func TestCleanDetailRemovesSecrets(t *testing.T) {
	token := "pxm_0123456789abcdef_" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	in := map[string]any{
		"secret_id": "db-main", "password": "hunter2", "token": token, "note": "used " + token + " once", "sql_hash": "abc",
		"nested": map[string]any{"authorization": "Bearer abcdefgh12345", "rows": 3}, "list": []string{"x " + token},
	}
	out := access.CleanDetail(in)
	for _, k := range []string{"password", "token"} {
		if _, has := out[k]; has {
			t.Errorf("%s was kept", k)
		}
	}
	if out["secret_id"] != "db-main" || out["sql_hash"] != "abc" {
		t.Fatalf("ids and hashes of statements are kept: %v", out)
	}
	if got := out["note"].(string); got != "used [removed] once" {
		t.Fatalf("note = %q", got)
	}
	if n := out["nested"].(map[string]any); len(n) != 1 || n["rows"] != 3 {
		t.Fatalf("nested = %v", n)
	}
	if l := out["list"].([]string); l[0] != "x [removed]" {
		t.Fatalf("list = %v", l)
	}
	if _, has := in["password"]; !has {
		t.Fatal("the map of the caller was changed")
	}
}

// [REQ-586] The memory log numbers lines, picks by the fields of a query, gives the newest first, drops the oldest at its limit and purges by age.
func TestMemoryAuditLog(t *testing.T) {
	now := t0
	log := access.NewMemoryAuditLog(3, func() time.Time { return now })
	ctx := context.Background()
	for i, a := range []string{"query_audit", "grant_created", "query_audit", "query_audit"} {
		now = t0.Add(time.Duration(i) * time.Hour)
		if err := log.Append(ctx, access.AuditEntry{Actor: "ada", Action: a, Outcome: access.OutcomeOK, Detail: map[string]any{"password": "x"}}); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := log.Query(ctx, access.AuditQuery{})
	if len(all) != 3 || all[0].Seq != 4 || all[2].Seq != 2 {
		t.Fatalf("the newest first and the oldest dropped: %+v", all)
	}
	if _, has := all[0].Detail["password"]; has {
		t.Fatal("the log keeps no password")
	}
	q, _ := log.Query(ctx, access.AuditQuery{Action: "query_audit", Limit: 1})
	if len(q) != 1 || q[0].Seq != 4 {
		t.Fatalf("query = %+v", q)
	}
	n, _ := log.Purge(ctx, t0.Add(150*time.Minute))
	left, _ := log.Query(ctx, access.AuditQuery{})
	if n != 2 || len(left) != 1 {
		t.Fatalf("purged %d, left %d", n, len(left))
	}
}

// [REQ-164] A full memory log drops the oldest lines one by one without copying itself at each line: it keeps the newest max lines whatever the number
// of lines it has seen, and a purge works on the lines it keeps.
func TestMemoryAuditLogKeepsTheNewestLinesWhenItIsFullForLong(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	log := access.NewMemoryAuditLog(5, func() time.Time { return now })
	for i := 1; i <= 23; i++ {
		now = now.Add(time.Minute)
		if err := log.Append(context.Background(), access.AuditEntry{Action: "a", Actor: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := log.Query(context.Background(), access.AuditQuery{Limit: 100})
	if err != nil || len(got) != 5 || got[0].Actor != "23" || got[4].Actor != "19" {
		t.Fatalf("%d lines, newest %v: %v", len(got), got, err)
	}
	n, err := log.Purge(context.Background(), now.Add(-2*time.Minute))
	if err != nil || n != 2 {
		t.Fatalf("purged %d: %v", n, err)
	}
	if got, _ = log.Query(context.Background(), access.AuditQuery{Limit: 100}); len(got) != 3 || got[0].Actor != "23" || got[2].Actor != "21" {
		t.Fatalf("after the purge: %v", got)
	}
}
