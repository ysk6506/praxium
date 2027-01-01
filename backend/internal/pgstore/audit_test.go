package pgstore

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// [REQ-586] [REQ-189] A line is added and read back with its fields; the table is picked by action, actor and target; the newest comes first.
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
	// REQ-189: a long window is read a page at a time: BeforeSeq picks the lines below a number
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

// [REQ-586]
// The retention deletes the old lines in batches, each in a transaction of its own, so that a pile of old lines is not one statement that the time limit of
// the writer can end (ADR-0209). A call stops at its limit and says that there may be more; the next call goes on; what was deleted stays deleted, and the
// lines inside the retention are never touched.
func TestAuditRetentionDeletesInBatchesAndGoesOnTheNextCall(t *testing.T) {
	ctx := context.Background()
	au := NewTestStore(t).Audit()
	defer func(b, m int) { purgeBatch, purgeMaxBatches = b, m }(purgeBatch, purgeMaxBatches)
	purgeBatch, purgeMaxBatches = 10, 2
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	fresh := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 45 {
		if err := au.Append(ctx, AuditLine{At: old.Add(time.Duration(i) * time.Minute), Actor: "ada", Action: "rest_read", Outcome: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 3 {
		if err := au.Append(ctx, AuditLine{At: fresh.Add(time.Duration(i) * time.Minute), Actor: "ada", Action: "rest_read", Outcome: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	before := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	total := int64(0)
	calls := 0
	for {
		n, err := au.Purge(ctx, before)
		if err != nil {
			t.Fatal(err)
		}
		calls++
		total += n
		if !au.PurgeLeft(n) {
			break
		}
		if n != 20 || calls > 5 {
			t.Fatalf("a call that stopped at its limit deleted %d after %d calls", n, calls)
		}
	}
	left, _ := au.Query(ctx, AuditPick{})
	if total != 45 || calls != 3 || len(left) != 3 || left[len(left)-1].At.Year() != 2030 {
		t.Fatalf("deleted %d in %d calls (20, 20, 5), left %d: %+v", total, calls, len(left), left)
	}
	if n, err := au.Purge(ctx, before); n != 0 || err != nil || au.PurgeLeft(n) {
		t.Errorf("nothing is left to delete: %d %v", n, err)
	}
	// the batch that ends a call exactly at its limit leaves nothing: the next call says so by deleting none
	for i := range 20 {
		_ = au.Append(ctx, AuditLine{At: old.Add(time.Duration(i) * time.Minute), Actor: "ada", Action: "rest_read", Outcome: "ok"})
	}
	n, err := au.Purge(ctx, before)
	if err != nil || n != 20 || !au.PurgeLeft(n) {
		t.Fatalf("a call that deleted exactly its limit: %d %v", n, err)
	}
	if n, err = au.Purge(ctx, before); n != 0 || err != nil {
		t.Errorf("and the next finds nothing: %d %v", n, err)
	}
	// a context that has ended stops the work between two batches, with what was deleted counted
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if n, err = au.Purge(cctx, before); err == nil || n != 0 {
		t.Errorf("a context that ended: %d %v", n, err)
	}
}

// holdWrites takes every connection of the write pool of the store with a transaction that stays open until release is closed, as the runs that apply
// do; it returns when all of them are held.
func holdWrites(t *testing.T, st *Store, n int) (release func()) {
	t.Helper()
	sh, err := st.rt.locate(graph.KGID{})
	if err != nil {
		t.Fatal(err)
	}
	stop, held := make(chan struct{}), make(chan struct{}, n)
	for i := 0; i < n; i++ {
		go func() {
			_ = sh.pool.TxOn(context.Background(), pgconn.WritePool, RoleApplier, false, func(tx *sql.Tx) error {
				if _, err := tx.ExecContext(context.Background(), `SELECT 1`); err != nil {
					return err
				}
				held <- struct{}{}
				<-stop
				return nil
			})
		}()
	}
	for i := 0; i < n; i++ {
		<-held
	}
	var once sync.Once
	release = func() { once.Do(func() { close(stop) }) }
	t.Cleanup(release)
	return release
}

// [REQ-586] [REQ-1195]
// A line of the audit record is written with the connections kept for it (ADR-0220): the read of a caller waits for its line, and the runs that hold every
// connection of the write pool must not leave it without. A store with no such connections leaves it waiting, which is what the kept ones are for.
func TestALineOfTheAuditRecordIsWrittenWhileTheRunsHoldTheWholeWritePool(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		audit int
	}{{"audit connections kept", 1}, {"no audit connections", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			dsn := pgconn.NewMigratedTestDatabase(t)
			st, err := Open(ctx, Config{DSN: dsn, MaxOpenConns: 2, AuditConns: tc.audit})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			release := holdWrites(t, st, 2)
			defer release()
			wctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			defer cancel()
			err = st.Audit().Append(wctx, AuditLine{Actor: "svc", ActorKind: "service_account", Action: "rest_read", TargetKind: "route", TargetID: "find", Outcome: "ok"})
			if tc.audit > 0 && err != nil {
				t.Fatalf("a line while the runs hold the write pool: %v", err)
			}
			if tc.audit == 0 && err == nil {
				t.Fatal("a line was written while every connection of the write pool was held: the check holds nothing")
			}
			release()
			lines, err := st.Audit().Query(ctx, AuditPick{Action: "rest_read"})
			if want := min(tc.audit, 1); err != nil || len(lines) != want {
				t.Fatalf("%d lines after the run, wanted %d: %v", len(lines), want, err)
			}
		})
	}
}

// [REQ-1321]
// A pick by a period, by the beginning of an action, by who did it or by what it was about is answered by an index of the table and not by a read of all of it,
// and gives the lines it names with the escape of a pattern (a percent sign or an underscore in a prefix is itself). The table has a long history: a plan that
// reads every line would be the slowness of the first big deployment.
func TestAuditPickIsAnsweredByAnIndex(t *testing.T) {
	ctx := context.Background()
	au := NewTestStore(t).Audit()
	sh, err := au.shard()
	if err != nil {
		t.Fatal(err)
	}
	// 150000 lines, one a second, from many actors, targets and about thirty actions; the lines of the window under test are few
	if err := execOnShard(ctx, sh, `INSERT INTO audit_record (at, actor, actor_kind, action, target_kind, target_id, outcome)
		SELECT timestamptz '2029-01-01 00:00:00+00' + (g || ' seconds')::interval, 'user' || (g % 700), 'person', 'action_' || (g % 29), 'grant', 'target' || (g % 9000), 'ok'
		FROM generate_series(1, 150000) AS g`); err != nil {
		t.Fatal(err)
	}
	if err := execOnShard(ctx, sh, `INSERT INTO audit_record (at, actor, actor_kind, action, target_kind, target_id, outcome)
		VALUES ('2029-01-01 12:00:00+00', 'ada', 'person', 'grant_created', 'grant', 'g1', 'ok'), ('2029-01-01 12:00:01+00', 'ada', 'person', 'grantXcreated', 'grant', 'g2', 'ok'),
		       ('2029-01-01 12:00:02+00', 'ada', 'person', '100%_done', 'grant', 'g3', 'ok')`); err != nil {
		t.Fatal(err)
	}
	if err := execOnShard(ctx, sh, `ANALYZE audit_record`); err != nil {
		t.Fatal(err)
	}
	since, until := time.Date(2029, 1, 1, 11, 0, 0, 0, time.UTC), time.Date(2029, 1, 1, 13, 0, 0, 0, time.UTC)
	for name, pick := range map[string]AuditPick{
		"a period":                          {Since: since, Until: until},
		"a period far from the newest":      {Since: since, Until: until, Limit: 10},
		"the beginning of an action":        {ActionPrefix: "action_1", Since: since, Until: until},
		"actions of a list and a day":       {Actions: []string{"action_3", "action_4"}, Since: since, Until: until},
		"who did it":                        {Actor: "user17"},
		"who did it, of a list":             {Actors: []string{"user17", "user18"}},
		"what it was about":                 {TargetID: "target77"},
		"the beginning of an action, alone": {ActionPrefix: "action_2"},
		"the action, and nothing else":      {Action: "action_5"},
		"an action and an outcome list":     {Action: "action_5", Outcomes: []string{"ok", "refused"}},
	} {
		q, args := auditSelect(pick)
		var plan strings.Builder
		err := sh.tx(ctx, RoleAPIRead, true, func(tx *sql.Tx) error {
			rows, qerr := tx.QueryContext(ctx, "EXPLAIN "+q, args...)
			if qerr != nil {
				return qerr
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var line string
				if qerr = rows.Scan(&line); qerr != nil {
					return qerr
				}
				plan.WriteString(line + "\n")
			}
			return rows.Err()
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(plan.String(), "Seq Scan on audit_record") {
			t.Errorf("%s: the plan reads the whole table:\n%s", name, plan.String())
		}
	}
	// the lines the picks name
	got, err := au.Query(ctx, AuditPick{ActionPrefix: "grant_", Since: since, Until: until})
	if err != nil || len(got) != 1 || got[0].Action != "grant_created" {
		t.Fatalf("the beginning grant_ is not the pattern grant_ (an underscore is itself): %+v %v", got, err)
	}
	got, _ = au.Query(ctx, AuditPick{ActionPrefix: "100%", Since: since, Until: until})
	if len(got) != 1 || got[0].Action != "100%_done" {
		t.Fatalf("a percent sign of a prefix is itself: %+v", got)
	}
	got, _ = au.Query(ctx, AuditPick{Actors: []string{"ada", "nobody"}, TargetIDs: []string{"g1", "g3"}, Outcomes: []string{"ok"}})
	if len(got) != 2 || got[0].TargetID != "g3" || got[1].TargetID != "g1" {
		t.Fatalf("lists: %+v", got)
	}
}
