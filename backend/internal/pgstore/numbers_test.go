package pgstore

import (
	"context"
	"database/sql"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// [REQ-1197] The store says the numbers its database has: the last migration applied, the storage format and the generator of the storage schema of each KG.
func TestNumbersSaysWhatTheDatabaseHas(t *testing.T) {
	r := oiaRigOf(t)
	w := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 2)
	got, err := w.st.Numbers(context.Background())
	noErr(t, "numbers", err)
	built, err := pgconn.MigrationsInBuild()
	noErr(t, "migrations of the build", err)
	if got.MigrationsApplied != built || got.StorageFormat != pgconn.StorageFormat {
		t.Errorf("migrations %d (build %d), storage format %d (build %d)", got.MigrationsApplied, built, got.StorageFormat, pgconn.StorageFormat)
	}
	if len(got.KGs) != 1 || got.KGs[0].KG != r.kg || got.KGs[0].Name != "oia" || got.KGs[0].Generator != pgschema.GeneratorVersion {
		t.Errorf("the KGs: %+v", got.KGs)
	}
}

// [REQ-1601] A KG that has a change applied and no record of a move to the hash key of the installation is listed as hashed with the fixed key; an empty KG and a KG that
// was moved are not.
func TestNumbersListsTheKGsThatAreStillHashedWithTheFixedKey(t *testing.T) {
	r := oiaRigOf(t)
	w := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 2)
	ctx := context.Background()
	say := func(what string) bool {
		t.Helper()
		got, err := w.st.Numbers(ctx)
		noErr(t, what, err)
		if len(got.KGs) != 1 {
			t.Fatalf("%s: the KGs %+v", what, got.KGs)
		}
		return got.KGs[0].LegacyHashKey
	}
	db, err := sql.Open("postgres", r.dsn)
	noErr(t, "open", err)
	defer func() { _ = db.Close() }()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, q, args...)
		noErr(t, q, err)
	}
	var kgNo int64
	noErr(t, "kg number", db.QueryRowContext(ctx, `SELECT kg_no FROM kg_catalog`).Scan(&kgNo))
	head := pgschema.TableRef(kgNo, pgschema.TableHead)
	exec(`UPDATE ` + head + ` SET applied_seq = 0`)
	if say("empty") {
		t.Error("a KG with no change is listed")
	}
	exec(`UPDATE ` + head + ` SET applied_seq = 3`)
	if !say("with rows") {
		t.Error("a KG with rows and no record of a move is not listed")
	}
	exec(`INSERT INTO kg_hash_key (kg_id, gen, from_seq, moved_at) VALUES ($1, 2, 3, now())`, r.kg.String())
	if say("moved") {
		t.Error("a KG that was moved is listed")
	}
}
