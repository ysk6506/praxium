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

func TestV2eTheTestStoreMakesKGsAndTheCatalogFindsThemByIdNameAndMain(t *testing.T) {
	pgstorerig.SxParallel(t) // its store is on a database of its own (ADR-0159)
	st, ctx := pgstore.NewTestStoreWith(t, pgstore.LeaseClockDB), context.Background()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(5))
	clock := kernel.NewManualClock(time.Unix(2000, 0))
	prodID, err := kernel.NewID[graph.KGKind](ids, "kg")
	pgstorerig.NoErr(t, "id", err)
	prod, err := st.CreateKG(ctx, graph.KG{ID: prodID, Name: "prod", Role: graph.RoleProduction, DefinitionSetHash: fx.Reg.Hash(), CreatedAt: clock.Now()})
	pgstorerig.NoErr(t, "production", err)
	cand := graph.KG{Name: "cand", Role: graph.RoleCandidate, BaseKGID: prod.ID, DefinitionSetHash: fx.Reg.Hash(), CreatedAt: clock.Now()}
	cand.ID, err = kernel.NewID[graph.KGKind](ids, "kg")
	pgstorerig.NoErr(t, "id", err)
	cand, err = st.CreateKG(ctx, cand)
	pgstorerig.NoErr(t, "candidate", err)
	for _, ref := range []string{"main", "prod", prod.ID.String()} {
		got, err := st.GetKG(ctx, ref)
		if err != nil || got.ID != prod.ID || got.State != graph.StateBuilding {
			t.Fatalf("%s: %+v %v", ref, got, err)
		}
	}
	got, err := st.GetKG(ctx, "cand")
	if err != nil || got.BaseKGID != prod.ID || got.Role != graph.RoleCandidate {
		t.Fatalf("candidate %+v %v", got, err)
	}
	list, err := st.ListKGs(ctx)
	if err != nil || len(list) != 2 || list[0].ID != prod.ID {
		t.Fatalf("list %v %v", list, err)
	}
	_, err = st.GetKG(ctx, "nothing")
	pgstorerig.WantCode(t, "unknown", err, graph.CodeKGNotFound)
	other := cand
	other.ID, other.Name = prod.ID, "again"
	_, err = st.CreateKG(ctx, other)
	pgstorerig.WantCode(t, "id taken", err, kernel.CodeConflict)
	other.ID, other.DefinitionSetHash = cand.ID, kernel.Hash{9}
	_, err = st.CreateKG(ctx, other)
	pgstorerig.WantCode(t, "another definition set", err, kernel.CodeInvalidValue)
	pgstorerig.NoErr(t, "delete", st.DeleteKG(ctx, cand.ID))
	if list, _ = st.ListKGs(ctx); len(list) != 1 {
		t.Fatalf("list after the delete: %v", list)
	}
}
