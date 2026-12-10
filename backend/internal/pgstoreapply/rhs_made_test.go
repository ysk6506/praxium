package pgstoreapply

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"testing"
	"time"
)

// [REQ-795]
// A KG made from the model of a set with a number writes the first row of its record in the transaction that makes it: the number, the
// effective hash, the hash of the model, from the first change. A server of an older set with another model then judges itself behind and
// not ahead (without the row the KG would read as the set 0). A KG of the set 0 has no row, which says the same as one would.
func TestRhsAKGMadeFromASetWithANumberSaysSoInItsRecord(t *testing.T) {
	pgstorerig.SxParallel(t)
	ctx := context.Background()
	dsn := pgstore.NewTestDatabase(t)
	base, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	pgstorerig.NoErr(t, "the model of the tests", err)
	std, err := base(kernel.Hash{})
	pgstorerig.NoErr(t, "the standard model", err)
	org := pgstorerig.PxtOrgModelOn(t, std)
	org.DefinitionSetNo, org.DefinitionSet = 3, kernel.HashBytes([]byte("rhs D-3"))
	open := func(m pgstore.SchemaModel) *pgstore.Store {
		t.Helper()
		st, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn, Models: pgstorerig.OiaFixed(m)})
		pgstorerig.NoErr(t, "open", err)
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	at := time.Date(2031, 5, 1, 0, 0, 0, 0, time.UTC)
	maker := open(org)
	kg, err := maker.CreateKG(ctx, graph.KG{ID: pgstorerig.SxKG(t, 0xe01), Name: "rhs", Role: graph.RoleTest, DefinitionSetHash: org.DefinitionSet, CreatedAt: at})
	pgstorerig.NoErr(t, "make the KG of D-3", err)
	events, err := maker.DefinitionEvents(ctx, kg.ID)
	pgstorerig.NoErr(t, "the record", err)
	want := graph.DefinitionEvent{Ordinal: 1, SetNo: 3, SetHash: org.DefinitionSet, ModelHash: org.Registry.Hash(), FromSeq: 1, Generation: 1,
		Cause: graph.DefinitionsFollow, At: at}
	if len(events) != 1 || events[0] != want {
		t.Fatalf("the record of the KG made from D-3: %+v, want %+v", events, want)
	}
	pgstorerig.NoErr(t, "a write of the server of the set", maker.WriteRefusal(ctx, kg.ID))

	older := std
	older.DefinitionSetNo, older.DefinitionSet = 2, kernel.HashBytes([]byte("rhs D-2"))
	if err := open(older).WriteRefusal(ctx, kg.ID); pgstore.MismatchReason(err) != pgstore.ReasonServerBehind {
		t.Fatalf("a server of D-2 judges itself: %v", err)
	}

	plain, err := open(std).CreateKG(ctx, graph.KG{ID: pgstorerig.SxKG(t, 0xe02), Name: "rhs-std", Role: graph.RoleTest, DefinitionSetHash: std.Registry.Hash(), CreatedAt: at})
	pgstorerig.NoErr(t, "make a KG of the set 0", err)
	if events, err := maker.DefinitionEvents(ctx, plain.ID); err != nil || len(events) != 0 {
		t.Fatalf("a KG of the set 0 has a row: %+v %v", events, err)
	}
}
