package pgstorerig

import (
	"context"
	"database/sql"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	goslices "slices"
)

// igtStripIngest turns a KG that this build made into one that the generator before made: the ingestion tables
// are dropped and the record says the generator 2.
func IgtStripIngest(t TB, admin *sql.DB, schema string, kg graph.KGID) {
	t.Helper()
	names := goslices.Clone(pgschema.IngestTables())
	goslices.Reverse(names)
	for _, n := range names {
		SxRun(t, admin, `DROP TABLE IF EXISTS "`+schema+`"."`+n+`" CASCADE`)
	}
	SxRun(t, admin, `UPDATE kg_schema_state SET generator_version = 2, manifest = jsonb_set(manifest, '{generator_version}', '2') WHERE kg_id = $1`, kg.String())
}

// igtOpenStandard opens a store that holds the standard model (so it can make KGs) and an administrator's
// connection to its database.
func IgtOpenStandard(t TB) (*pgstore.Store, *sql.DB) {
	t.Helper()
	SxParallel(t)
	dsn := pgstore.NewTestDatabase(t)
	models, err := pgstore.StandardModels(true)
	if err != nil {
		t.Fatal(err)
	}
	st, err := pgstore.Open(context.Background(), pgstore.Config{DSN: dsn, Models: models})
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
