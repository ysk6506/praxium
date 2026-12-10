package pgstoreapply

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"strings"
	"sync"
	"testing"
)

// kgmShape is the query schemas of the KG of number no, by their place in pgschema.QuerySchemaNames: every relation with its kind and
// its columns, every function, and what each role of the KG may use and read there.
func kgmShape(t *testing.T, admin *sql.DB, no int64) string {
	t.Helper()
	roles := pgschema.QueryRoleNames(pgstorerig.SxText(t, admin, `SELECT token FROM install_token WHERE id = 1`), no)
	var out []string
	for i, name := range pgschema.QuerySchemaNames(no) {
		rels := pgstorerig.SxText(t, admin, `SELECT COALESCE(string_agg(c.relname || ':' || c.relkind::text || ':' || COALESCE((SELECT string_agg(a.attname, ',' ORDER BY a.attnum)
			FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped), ''), ';' ORDER BY c.relname), '')
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1`, name)
		funcs := pgstorerig.SxText(t, admin, `SELECT COALESCE(string_agg(p.proname, ',' ORDER BY p.proname), '') FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = $1`, name)
		var rights []string
		for j, role := range roles {
			rights = append(rights, fmt.Sprintf("%d:%s:%d", j, pgstorerig.SxText(t, admin, `SELECT has_schema_privilege($1, $2, 'USAGE')::text`, role, name),
				pgstorerig.SxInt(t, admin, `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $2
					AND has_table_privilege($1, c.oid, 'SELECT')`, role, name)))
		}
		out = append(out, fmt.Sprintf("%d|%s|%s|%s", i, rels, funcs, strings.Join(rights, " ")))
	}
	return strings.Join(out, "\n")
}

// kgmOIDs is the object number of every query schema of the KG of number no: a schema made again has another.
func kgmOIDs(t *testing.T, admin *sql.DB, no int64) string {
	t.Helper()
	return pgstorerig.SxText(t, admin, `SELECT COALESCE(string_agg(oid::text, ',' ORDER BY nspname), '') FROM pg_namespace WHERE nspname = ANY (string_to_array($1, ','))`,
		strings.Join(pgschema.QuerySchemaNames(no), ","))
}

// [REQ-921]
func TestKgmAQuerySchemaLeftStaleByAnAdjustmentThatStoppedIsMadeAgainWhenAServerStartsAndIsThenAsIfMadeWhole(t *testing.T) {
	ctx := context.Background()
	m := pgstorerig.QscModel(t)
	st, admin, dsn := kgmOpen(t, &m)
	first := kgmKG(t, m, 1)
	if _, err := st.CreateKG(ctx, first); err != nil {
		t.Fatal(err)
	}
	added := pgstorerig.QscModelNamed(t, "serial", pgstorerig.SxProp(t, "pr.machine.rack", "rack", 22, "vt.string", model.ChangeSlow))
	kgmStopAt(st, 1, nil)
	if _, err := st.AdjustStorageSchema(ctx, first.ID, added); !errors.Is(err, errKgmStop) {
		t.Fatalf("the adjustment that stops: %v", err)
	}
	st.SchemaSeen = nil
	if err := st.CheckStorageSchema(ctx, first.ID, added); err != nil {
		t.Fatalf("the storage schema is not adjusted: %v", err)
	}
	// the server that starts holds the new model and makes again the query schemas that are stale, and only those
	m = added
	server := kgmServer(t, dsn, &m)
	steps := kgmCount(server)
	done, err := server.AdjustOldSchemas(ctx)
	if err != nil || len(done) != 1 || !done[0].Adjusted || done[0].KG != first.ID {
		t.Fatalf("the server that starts: %+v, %v", done, err)
	}
	if steps[pgstore.SchemaStepQuery] == 0 || steps[pgstore.SchemaStepQuery]+steps[pgstore.SchemaStepFresh] != len(pgschema.QuerySchemaNames(1)) {
		t.Errorf("the server that starts ran %v", steps)
	}
	second := kgmKG(t, added, 2)
	if _, err := server.CreateKG(ctx, second); err != nil {
		t.Fatal(err)
	}
	if a, b := kgmShape(t, admin, 1), kgmShape(t, admin, 2); a != b {
		t.Errorf("the query schemas made again are not those of a KG made whole:\n%s\n---\n%s", a, b)
	}
	// a server that starts again finds every query schema right and touches none
	oids := kgmOIDs(t, admin, 1)
	clear(steps)
	if done, err := server.AdjustOldSchemas(ctx); err != nil || len(done) != 0 {
		t.Errorf("a second start: %+v, %v", done, err)
	}
	if len(steps) != 0 || kgmOIDs(t, admin, 1) != oids {
		t.Errorf("a second start ran %v", steps)
	}
}

// A rename alone leaves the hash of the model as it was, so the storage schema has nothing to follow; the steps of the query schema
// carry the new name, and the mark tells the server that starts.
//
// [REQ-921]
func TestKgmARenameAloneIsFollowedByTheQuerySchemasWhenAServerStarts(t *testing.T) {
	ctx := context.Background()
	m := pgstorerig.QscModel(t)
	_, admin, dsn := kgmOpen(t, &m)
	if _, err := kgmServer(t, dsn, &m).CreateKG(ctx, kgmKG(t, m, 1)); err != nil {
		t.Fatal(err)
	}
	m = pgstorerig.QscModelNamed(t, "serial_no")
	done, err := kgmServer(t, dsn, &m).AdjustOldSchemas(ctx)
	if err != nil || len(done) != 1 || !done[0].Adjusted {
		t.Fatalf("the server that starts with the rename: %+v, %v", done, err)
	}
	machine := pgschema.QuoteIdent(pgschema.QuerySchemaName(1, model.SensitivityOpen, false)) + ".machine"
	if cols := pgstorerig.SxText(t, admin, `SELECT string_agg(attname, ',' ORDER BY attnum) FROM pg_attribute WHERE attrelid = $1::regclass AND attnum > 0`, machine); !strings.Contains(cols, "serial_no") || strings.Contains(cols, "serial,") {
		t.Errorf("the view of the machine after the rename: %s", cols)
	}
}

// [REQ-921]
func TestKgmServersThatStartTogetherMakeEachStaleQuerySchemaOnce(t *testing.T) {
	ctx := context.Background()
	m := pgstorerig.QscModel(t)
	_, admin, dsn := kgmOpen(t, &m)
	servers := []*pgstore.Store{kgmServer(t, dsn, &m), kgmServer(t, dsn, &m)}
	kg := kgmKG(t, m, 1)
	if _, err := servers[0].CreateKG(ctx, kg); err != nil {
		t.Fatal(err)
	}
	// the query schemas of a KG made before their marks have none
	for _, name := range pgschema.QuerySchemaNames(1) {
		pgstorerig.SxRun(t, admin, `COMMENT ON SCHEMA `+pgschema.QuoteIdent(name)+` IS NULL`)
	}
	var mu sync.Mutex
	made := 0
	for _, s := range servers {
		s.SchemaSeen = func(_ context.Context, step string, _ *sql.Tx) error {
			mu.Lock()
			defer mu.Unlock()
			if step == pgstore.SchemaStepQuery {
				made++
			}
			return nil
		}
	}
	var wg sync.WaitGroup
	errs := make([]error, len(servers))
	for i, s := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.AdjustOldSchemas(ctx)
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if want := len(pgschema.QuerySchemaNames(1)); made != want {
		t.Errorf("the servers made %d query schemas, want each of the %d once", made, want)
	}
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'q\_1\_%' AND obj_description(oid, 'pg_namespace') LIKE $1`, pgstore.QueryMarkPrefix+"%"); n != made {
		t.Errorf("%d query schemas have their mark", n)
	}
}

// [REQ-921]
func TestKgmTheModelWithoutAQuerySchemaMakesAKGInOneTransactionAndAServerThatStartsMakesNone(t *testing.T) {
	ctx := context.Background()
	st, admin, _ := kgdOpen(t)
	steps := kgmCount(st)
	pgstorerig.PgsrcKG(t, st, admin, 1, 0)
	if len(steps) != 1 || steps[pgstore.SchemaStepMake] != 1 {
		t.Errorf("making a KG of the model without a query schema ran %v", steps)
	}
	if done, err := st.AdjustOldSchemas(ctx); err != nil || len(done) != 0 {
		t.Errorf("a server that starts: %+v, %v", done, err)
	}
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'q\_%'`) + pgstorerig.SxInt(t, admin, `SELECT count(*) FROM kg_making`); n != 0 {
		t.Errorf("%d query schemas or marks", n)
	}
}
