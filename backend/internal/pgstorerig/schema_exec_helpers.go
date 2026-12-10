package pgstorerig

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

func SxKG(t TB, n int) graph.KGID {
	t.Helper()
	id, err := kernel.ParseID[graph.KGKind](fmt.Sprintf("kg-%016x", n))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// sxSerial are the tests on an empty database that run alone, after the others of this unit (ADR-0120): the ones that hold the plans
// of the planner or a time to what they expect, and the ones that measure locks or wait for one with a time limit.
var SxSerial = map[string]bool{
	"TestTheIndexOfTheSearchSetIsTheOneTheQueryPlannerChooses":                                   true,
	"TestIngestMakingAndDroppingAKGOfTheStandardModelFitsInTheDefaultLockTable":                  true,
	"TestIngestTheDigestOfAChunkInSQLIsTheDigestTheGoCodeGives":                                  true,
	"TestIngestPuttingASourceToAKGDoesNotWaitForAnotherSourceThatIsBeingReceived":                true,
	"TestQscATypeViewReadsOneObjectByAnIndexAndTheViewOfAParentIsAUnionAllOfTheTablesOfItsTypes": true,
	"TestQscTheLinksOfAnObjectAreReadFromTheIndexAloneByTheirNumber":                             true,
	"TestQscTheTimeToBuildAllTheViewsAgainIsMeasuredByKindOfStatement":                           true,
}

// sxParallel lets the test run beside the other tests of this unit, each on its own empty database, unless it is one of sxSerial.
func SxParallel(t TB) {
	if !SxSerial[t.Name()] {
		pgconn.TestInParallel(t)
	}
}

// sxOpen is a store on a new empty database (not a copy of a template: the tests of the query schema make roles named by the
// token of the installation that the migrations of this database made).
func SxOpen(t TB) (*pgstore.Store, *sql.DB) {
	t.Helper()
	SxParallel(t)
	dsn := pgstore.NewTestDatabase(t)
	st, err := pgstore.Open(context.Background(), pgstore.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	return st, admin
}

func SxInt(t TB, admin *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := admin.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func SxText(t TB, admin *sql.DB, query string, args ...any) string {
	t.Helper()
	var s string
	if err := admin.QueryRowContext(context.Background(), query, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return s
}

func SxRun(t TB, admin *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := admin.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// sxSnapshot is the schema as one text: every relation with its kind and file number, and the row of the state.
func SxSnapshot(t TB, admin *sql.DB, schema string) string {
	t.Helper()
	rels := SxText(t, admin, `SELECT COALESCE(string_agg(c.relname || ':' || c.relkind::text || ':' || c.relfilenode::text, ',' ORDER BY c.relname), '')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1`, schema)
	row := SxText(t, admin, `SELECT COALESCE(string_agg(k::text, ';'), '') FROM kg_schema_state k`)
	return rels + "|" + row
}

func SxStandard(t TB, withStats bool) pgstore.SchemaModel {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	search, err := pgschema.DefaultSearchSet(reg)
	if err != nil {
		t.Fatal(err)
	}
	return pgstore.SchemaModel{Registry: reg, Search: search, WithStats: withStats}
}

func SxID[K any](t TB, raw string) kernel.ID[K] {
	t.Helper()
	id, err := kernel.ParseID[K](raw)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func SxProp(t TB, id, name string, no int, vt string, class model.ChangeClass) model.Property {
	t.Helper()
	return model.Property{ID: SxID[model.PropertyKind](t, id), AttrNo: no, Name: name, ValueType: SxID[model.ValueTypeKind](t, vt), ChangeClass: class}
}

func SxType(t TB, id string, no int, name string, props ...model.Property) model.ObjectType {
	t.Helper()
	return model.ObjectType{
		ID: SxID[model.ObjectTypeKind](t, id), TypeNo: no, Name: name, Namespace: model.NamespaceStd,
		Layer: model.LayerHardware, Status: model.StatusActive, Properties: props,
		Traits: []model.TraitID{SxID[model.TraitKind](t, "tr.common")},
	}
}
