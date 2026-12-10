package pgstore

import (
	"context"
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
