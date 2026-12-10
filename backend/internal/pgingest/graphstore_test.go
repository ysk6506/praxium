package pgingest

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The graph stores a person registered are kept and changed, a store that a KG is copied into cannot be deleted, a fixed graph name belongs to
// one KG of a store, and the binding of a KG goes with the KG.
//
// [REQ-467] [REQ-468] [REQ-1180]
func TestPgiGraphStoresAreKeptAndTheStoreOfAKGIsBoundAndGoesWithTheKG(t *testing.T) {
	e := pgiOpen(t)
	one, two := e.kg(t, 1), e.kg(t, 2)
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	st := graph.GraphStore{ID: "falkor-a", Kind: graph.GraphStoreKindFalkorDB, Addr: "falkor.example.test:6379", User: "reader", TLS: true,
		CAPEM: "pem", PasswordSecret: "sec_falkor", MaxSensitivity: model.SensitivityOpen, CreatedAt: at, UpdatedAt: at}
	if err := e.st.CreateGraphStore(e.ctx, st); err != nil {
		t.Fatal(err)
	}
	if err := e.st.CreateGraphStore(e.ctx, st); kernel.CodeOf(err) != kernel.CodeConflict {
		t.Fatalf("a store of the same id is a conflict: %v", err)
	}
	if got, ok, err := e.st.GraphStore(e.ctx, "falkor-a"); err != nil || !ok || got != st {
		t.Fatalf("read back %+v %v %v", got, ok, err)
	}
	if _, ok, err := e.st.GraphStore(e.ctx, "nothing"); err != nil || ok {
		t.Fatalf("no store: %v %v", ok, err)
	}
	later := at.Add(time.Hour)
	changed := st
	changed.Addr, changed.PasswordSecret, changed.UpdatedAt, changed.CreatedAt = "other.example.test:6380", "", later, later
	changed.MaxSensitivity = model.SensitivityRestricted
	if err := e.st.UpdateGraphStore(e.ctx, changed); err != nil {
		t.Fatal(err)
	}
	got, _, _ := e.st.GraphStore(e.ctx, "falkor-a")
	if got.Addr != "other.example.test:6380" || got.PasswordSecret != "" || !got.CreatedAt.Equal(at) || !got.UpdatedAt.Equal(later) || got.MaxSensitivity != model.SensitivityRestricted {
		t.Fatalf("a change keeps the creation time: %+v", got)
	}
	changed.ID = "nothing"
	if err := e.st.UpdateGraphStore(e.ctx, changed); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("a store that is not there: %v", err)
	}
	if list, err := e.st.ListGraphStores(e.ctx); err != nil || len(list) != 1 || list[0].ID != "falkor-a" {
		t.Fatalf("list %+v %v", list, err)
	}

	if _, ok, err := e.st.KGGraphStore(e.ctx, one.ID); err != nil || ok {
		t.Fatalf("a KG is bound to nothing at first: %v %v", ok, err)
	}
	if err := e.st.SetKGGraphStore(e.ctx, graph.KGGraphStore{KG: one.ID, Store: "nothing"}); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("a KG is not bound to a store that is not there: %v", err)
	}
	if err := e.st.SetKGGraphStore(e.ctx, graph.KGGraphStore{KG: one.ID, Store: "falkor-a", Graph: "shared"}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetKGGraphStore(e.ctx, graph.KGGraphStore{KG: two.ID, Store: "falkor-a", Graph: "shared"}); kernel.CodeOf(err) != kernel.CodeConflict {
		t.Fatalf("a fixed graph name belongs to one KG of a store: %v", err)
	}
	if err := e.st.SetKGGraphStore(e.ctx, graph.KGGraphStore{KG: two.ID, Store: "falkor-a", Graph: "g_{kg}"}); err != nil {
		t.Fatalf("a name with {kg} differs by the KG: %v", err)
	}
	if err := e.st.SetKGGraphStore(e.ctx, graph.KGGraphStore{KG: one.ID, Store: "falkor-a", Graph: ""}); err != nil {
		t.Fatalf("a KG may change its binding: %v", err)
	}
	if b, ok, err := e.st.KGGraphStore(e.ctx, one.ID); err != nil || !ok || b.Store != "falkor-a" || b.Graph != "" {
		t.Fatalf("the binding is %+v %v %v", b, ok, err)
	}
	if err := e.st.DeleteGraphStore(e.ctx, "falkor-a"); kernel.CodeOf(err) != kernel.CodeConflict {
		t.Fatalf("a store that a KG uses is not deleted: %v", err)
	}
	if err := e.st.ClearKGGraphStore(e.ctx, two.ID); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `DELETE FROM kg_catalog WHERE kg_id = $1`, one.ID.String())
	if n := e.count(t, `SELECT count(*) FROM kg_graph_store`); n != 0 {
		t.Fatalf("the binding goes with the KG, %d are left", n)
	}
	if err := e.st.DeleteGraphStore(e.ctx, "falkor-a"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DeleteGraphStore(e.ctx, "falkor-a"); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("a store that is gone: %v", err)
	}
}
