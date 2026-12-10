package pgstoreapply

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"strings"
	"sync"
	"testing"
	"time"
)

// errKgmStop is the error a test stops a making with.
var errKgmStop = errors.New("the making stops here")

// kgmOpen opens a store that holds the model *m on a new empty database (the query schemas make roles named by its token), and a
// connection to look at it; it returns the DSN too, for another server.
func kgmOpen(t *testing.T, m *pgstore.SchemaModel) (*pgstore.Store, *sql.DB, string) {
	t.Helper()
	pgstorerig.SxParallel(t)
	dsn := pgstore.NewTestDatabase(t)
	st := kgmServer(t, dsn, m)
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	return st, admin, dsn
}

// kgmServer opens a store on the database that holds the model *m for every definition set: a test changes *m to give the next
// server another model.
func kgmServer(t *testing.T, dsn string, m *pgstore.SchemaModel) *pgstore.Store {
	t.Helper()
	st, err := pgstore.Open(context.Background(), pgstore.Config{DSN: dsn, Models: func(kernel.Hash) (pgstore.SchemaModel, error) { return *m, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// kgmKG is a KG of the model, of the id and the name n gives.
func kgmKG(t *testing.T, m pgstore.SchemaModel, n int) graph.KG {
	t.Helper()
	return graph.KG{ID: pgstorerig.SxKG(t, n), Name: fmt.Sprintf("kgm%d", n), Role: graph.RoleTest, DefinitionSetHash: m.Registry.Hash(), CreatedAt: time.Unix(1000, 0)}
}

// kgmGone is what kgmLeft says of a KG that left nothing.
const kgmGone = "listed=0 making=0 deleting=0 record=0 storage=0 query=0 roles=0"

// kgmLeft is what the database holds of the KG of number no: its row of the list, its marks, its record, its storage schema, its
// query schemas and its roles.
func kgmLeft(t *testing.T, admin *sql.DB, kg graph.KGID, no int64) string {
	t.Helper()
	token := pgstorerig.SxText(t, admin, `SELECT token FROM install_token WHERE id = 1`)
	return fmt.Sprintf("listed=%d making=%d deleting=%d record=%d storage=%d query=%d roles=%d",
		pgstorerig.SxInt(t, admin, `SELECT count(*) FROM kg_catalog WHERE kg_id = $1`, kg.String()),
		pgstorerig.SxInt(t, admin, `SELECT count(*) FROM kg_making WHERE kg_id = $1`, kg.String()),
		pgstorerig.SxInt(t, admin, `SELECT count(*) FROM kg_deleting WHERE kg_id = $1`, kg.String()),
		pgstorerig.SxInt(t, admin, `SELECT count(*) FROM kg_schema_state WHERE kg_id = $1`, kg.String()),
		pgstorerig.SxInt(t, admin, `SELECT count(*) FROM pg_namespace WHERE nspname = $1`, pgschema.SchemaName(no)),
		pgstorerig.SxInt(t, admin, `SELECT count(*) FROM pg_namespace WHERE nspname = ANY (string_to_array($1, ','))`, strings.Join(pgschema.QuerySchemaNames(no), ",")),
		pgstorerig.SxInt(t, admin, `SELECT count(*) FROM pg_roles WHERE rolname = ANY (string_to_array($1, ','))`, strings.Join(pgschema.QueryRoleNames(token, no), ",")))
}

// kgmStopAt makes the store stop at its n-th transaction of a query schema with errKgmStop. With cancel, the context of the work is
// cancelled there too, as a server that dies does: what was made cannot be deleted by the making.
func kgmStopAt(st *pgstore.Store, n int, cancel context.CancelFunc) {
	seen := 0
	st.SchemaSeen = func(_ context.Context, step string, _ *sql.Tx) error {
		if step != pgstore.SchemaStepQuery && step != pgstore.SchemaStepFresh {
			return nil
		}
		if seen++; seen != n {
			return nil
		}
		if cancel != nil {
			cancel()
		}
		return errKgmStop
	}
}

// kgmCount makes the store count the transactions of its makings and adjustments by step.
func kgmCount(st *pgstore.Store) map[string]int {
	var mu sync.Mutex
	steps := map[string]int{}
	st.SchemaSeen = func(_ context.Context, step string, _ *sql.Tx) error {
		mu.Lock()
		defer mu.Unlock()
		steps[step]++
		return nil
	}
	return steps
}

// [REQ-920]
func TestKgmAMakingWhoseServerStopsIsClosedAndIsDeletedOnlyOnceItsTermIsOver(t *testing.T) {
	ctx := context.Background()
	m := pgstorerig.QscModel(t)
	st, admin, dsn := kgmOpen(t, &m)
	kg := kgmKG(t, m, 1)
	stopped, cancel := context.WithCancel(ctx)
	kgmStopAt(st, 2, cancel)
	if _, err := st.CreateKG(stopped, kg); !errors.Is(err, errKgmStop) {
		t.Fatalf("the making that stops: %v", err)
	}
	st.SchemaSeen = nil
	half := "listed=1 making=1 deleting=0 record=1 storage=1 query=1 roles=3"
	if got := kgmLeft(t, admin, kg.ID, 1); got != half {
		t.Fatalf("the making whose server stopped left %s", got)
	}
	kgdClosed(t, st, kg.ID, kg.Name)
	// before its term is over: a server that starts leaves it, and a KG of its name is a conflict
	if resumed, err := kgmServer(t, dsn, &m).ResumeAllWork(ctx); err != nil || len(resumed) != 0 {
		t.Errorf("a server that starts within the term ended %v: %v", resumed, err)
	}
	again := kgmKG(t, m, 2)
	again.Name = kg.Name
	if _, err := st.CreateKG(ctx, again); kernel.CodeOf(err) != kernel.CodeConflict {
		t.Errorf("a KG of the name of one being made: %v", err)
	}
	if got := kgmLeft(t, admin, kg.ID, 1); got != half {
		t.Errorf("within the term: %s", got)
	}
	// once the term is over, the KG of its name deletes it first
	pgstorerig.SxRun(t, admin, `UPDATE kg_making SET expires_at = now() - interval '1 second'`)
	made, err := st.CreateKG(ctx, again)
	if err != nil {
		t.Fatalf("a KG of the name of one whose term is over: %v", err)
	}
	if got := kgmLeft(t, admin, kg.ID, 1); got != kgmGone {
		t.Errorf("the making whose term is over: %s", got)
	}
	if got, err := st.GetKG(ctx, kg.Name); err != nil || got.ID != made.ID {
		t.Errorf("the name finds %v: %v", got.ID, err)
	}
	// and a server that starts deletes one whose term is over
	other := kgmKG(t, m, 3)
	stopped, cancel = context.WithCancel(ctx)
	kgmStopAt(st, 5, cancel)
	if _, err := st.CreateKG(stopped, other); !errors.Is(err, errKgmStop) {
		t.Fatalf("the making that stops: %v", err)
	}
	st.SchemaSeen = nil
	pgstorerig.SxRun(t, admin, `UPDATE kg_making SET expires_at = now() - interval '1 second'`)
	resumed, err := kgmServer(t, dsn, &m).ResumeAllWork(ctx)
	if err != nil || len(resumed) != 1 || resumed[0] != other.ID {
		t.Errorf("the server that starts after the term ended %v: %v", resumed, err)
	}
	if got := kgmLeft(t, admin, other.ID, 3); got != kgmGone {
		t.Errorf("after the server started: %s", got)
	}
}

// [REQ-920]
func TestKgmAMakingThatRunsPastItsTermOrWhoseKGIsDeletedStopsAndLeavesNothing(t *testing.T) {
	ctx := context.Background()
	m := pgstorerig.QscModel(t)
	st, admin, _ := kgmOpen(t, &m)
	for i, c := range []struct {
		what, statement string
		code            kernel.Code
	}{
		{"the term is over", `UPDATE kg_making SET expires_at = now() - interval '1 second' WHERE kg_id = $1`, kernel.CodeConflict},
		{"the KG is being deleted", `INSERT INTO kg_deleting (kg_id, started_at) VALUES ($1, now())`, graph.CodeKGNotFound},
	} {
		kg := kgmKG(t, m, 1+i)
		seen := 0
		st.SchemaSeen = func(ctx context.Context, step string, tx *sql.Tx) error {
			if step == pgstore.SchemaStepQuery {
				if seen++; seen == 2 {
					_, err := tx.ExecContext(ctx, c.statement, kg.ID.String())
					return err
				}
			}
			return nil
		}
		if _, err := st.CreateKG(ctx, kg); kernel.CodeOf(err) != c.code {
			t.Errorf("%s: the making ended with %v, want %s", c.what, err, c.code)
		}
		if got := kgmLeft(t, admin, kg.ID, int64(1+i)); got != kgmGone {
			t.Errorf("%s: the making left %s", c.what, got)
		}
	}
}

// [REQ-920]
func TestKgmAnExecutorThatMayNotMakeRolesMakesNoKGAndLeavesNothing(t *testing.T) {
	ctx := context.Background()
	pgstorerig.SxParallel(t)
	dsn := pgstore.NewTestDatabase(t)
	root, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	owner := "kgm_own_" + pgstorerig.SxText(t, root, `SELECT substr(md5(random()::text), 1, 10)`)
	pgstorerig.SxRun(t, root, `CREATE ROLE `+owner+` LOGIN NOCREATEROLE NOSUPERUSER`)
	pgstorerig.SxRun(t, root, `ALTER DATABASE `+pgschema.QuoteIdent(pgstorerig.SxText(t, root, `SELECT current_database()`))+` OWNER TO `+owner)
	own := strings.Replace(dsn, "user=praxium", "user="+owner, 1)
	if own == dsn {
		t.Fatalf("the DSN of the test server has no user to replace")
	}
	m := pgstorerig.QscModel(t)
	st := kgmServer(t, own, &m)
	kg := kgmKG(t, m, 1)
	if _, err := st.CreateKG(ctx, kg); err == nil || !strings.Contains(err.Error(), "right to make roles") {
		t.Fatalf("a KG made by an executor that may not make roles: %v", err)
	}
	if got := kgmLeft(t, root, kg.ID, 1); got != kgmGone {
		t.Errorf("the making left %s", got)
	}
}

// [REQ-920] [REQ-921]
func TestKgmTheTransactionsOfTheMakingFailInATransactionThatIsOver(t *testing.T) {
	ctx := context.Background()
	st, admin := pgstorerig.SxOpen(t)
	rec, err := st.CreateStorageSchema(ctx, pgstorerig.SxKG(t, 1), pgstorerig.QscModel(t))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := admin.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := pgstore.QueryMark(ctx, tx, "q_1_open"); err == nil {
		t.Error("a mark is read in a transaction that is over")
	}
	if err := pgstore.PartGoesOn(ctx, tx, pgstorerig.SxKG(t, 1), true); err == nil {
		t.Error("a part goes on in a transaction that is over")
	}
	if _, err := pgstore.JoinMaking(ctx, tx, rec, pgstorerig.QscModel(t), pgstore.BuildPlan); kernel.CodeOf(err) == kernel.CodeConflict || err == nil {
		t.Errorf("a making is joined in a transaction that is over: %v", err)
	}
}

// [REQ-921]
func TestKgmAServerThatStartsAndCannotMakeAStaleQuerySchemaSaysSoAndTheNextOneMakesIt(t *testing.T) {
	ctx := context.Background()
	m := pgstorerig.QscModel(t)
	st, admin, _ := kgmOpen(t, &m)
	kg := kgmKG(t, m, 1)
	if _, err := st.CreateKG(ctx, kg); err != nil {
		t.Fatal(err)
	}
	pgstorerig.SxRun(t, admin, `COMMENT ON SCHEMA `+pgschema.QuoteIdent(pgschema.QuerySchemaNames(1)[2])+` IS NULL`)
	kgmStopAt(st, 1, nil)
	if done, err := st.AdjustOldSchemas(ctx); err == nil || !strings.Contains(err.Error(), errKgmStop.Error()) || len(done) != 0 {
		t.Errorf("a start whose query schema fails: %+v, %v", done, err)
	}
	// a token that is not one stops the start before any query schema
	pgstorerig.SxRun(t, admin, `ALTER TABLE install_token DROP CONSTRAINT install_token_token_check`)
	token := pgstorerig.SxText(t, admin, `SELECT token FROM install_token`)
	pgstorerig.SxRun(t, admin, `UPDATE install_token SET token = 'NOT-A-TOKEN'`)
	steps := kgmCount(st)
	if _, err := st.AdjustOldSchemas(ctx); err == nil || len(steps) != 0 {
		t.Errorf("a start with a token that is not one: %v, %v", err, steps)
	}
	pgstorerig.SxRun(t, admin, `UPDATE install_token SET token = $1`, token)
	if done, err := st.AdjustOldSchemas(ctx); err != nil || len(done) != 1 || steps[pgstore.SchemaStepQuery] != 1 {
		t.Errorf("the next start: %+v, %v, %v", done, err, steps)
	}
}
