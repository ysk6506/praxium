package pgstore

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-586] A line is added and read back with its fields; the table is picked by action, actor and target; the newest comes first.
func TestAuditRecordAddsAndReadsLines(t *testing.T) {
	ctx := context.Background()
	au := NewTestStore(t).Audit()
	base := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	for i, a := range []string{"secret_opened", "query_audit", "secret_opened"} {
		err := au.Append(ctx, AuditLine{At: base.Add(time.Duration(i) * time.Hour), Actor: "run", ActorKind: "system_account", Action: a, TargetKind: "secret", TargetID: "db-main",
			Outcome: "ok", TraceID: "tr-1", Detail: `{"source_id":"rack_sheet","host":"db.example.test"}`})
		if err != nil {
			t.Fatal(err)
		}
	}
	all, err := au.Query(ctx, AuditPick{})
	if err != nil || len(all) != 3 || all[0].Seq < all[2].Seq || all[0].Action != "secret_opened" {
		t.Fatalf("all = %+v %v", all, err)
	}
	if !strings.Contains(all[0].Detail, "rack_sheet") || !all[0].At.Equal(base.Add(2*time.Hour)) {
		t.Fatalf("line = %+v", all[0])
	}
	opened, _ := au.Query(ctx, AuditPick{Action: "secret_opened", TargetID: "db-main", Since: base.Add(30 * time.Minute)})
	if len(opened) != 1 {
		t.Fatalf("picked by action and since: %+v", opened)
	}
	// [REQ-189] a long window is read a page at a time: BeforeSeq picks the lines below a number
	page1, _ := au.Query(ctx, AuditPick{Limit: 2})
	page2, _ := au.Query(ctx, AuditPick{Limit: 2, BeforeSeq: page1[len(page1)-1].Seq})
	if len(page1) != 2 || len(page2) != 1 || page2[0].Seq >= page1[1].Seq {
		t.Fatalf("pages: %+v %+v", page1, page2)
	}
	if err := au.Append(ctx, AuditLine{Actor: "x", Action: "a", Outcome: "weird", At: base}); err == nil {
		t.Fatal("an outcome that is not one of the five must be refused")
	}
	if err := au.Append(ctx, AuditLine{Actor: "x", Action: "a", Outcome: "ok", At: base, Detail: "not json"}); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Fatalf("a detail that is not JSON: %v", err)
	}
}

// [REQ-586] The database refuses to change, delete or truncate a line; the retention is the one way out, and it takes only the old lines.
func TestAuditRecordIsOnlyAddedTo(t *testing.T) {
	ctx := context.Background()
	st := NewTestStore(t)
	au := st.Audit()
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	fresh := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{old, fresh} {
		if err := au.Append(ctx, AuditLine{At: at, Actor: "ada", Action: "grant_created", Outcome: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	sh, err := au.shard()
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`UPDATE audit_record SET actor = 'eve'`, `DELETE FROM audit_record`, `TRUNCATE audit_record`} {
		if err := execOnShard(ctx, sh, stmt); err == nil || !strings.Contains(err.Error(), "only added to") {
			t.Errorf("%s was not refused: %v", stmt, err)
		}
	}
	n, err := au.Purge(ctx, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	left, _ := au.Query(ctx, AuditPick{})
	if err != nil || n != 1 || len(left) != 1 || left[0].At.Year() != 2030 {
		t.Fatalf("purged %d, left %+v, %v", n, left, err)
	}
}

// execOnShard runs one statement in its own transaction as the writer, for the statements the table must refuse.
func execOnShard(ctx context.Context, sh *shard, stmt string) error {
	return sh.tx(ctx, RoleApplier, false, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, stmt)
		return err
	})
}
