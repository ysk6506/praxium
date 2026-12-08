package pgingest

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The state of the copy of a KG into a graph is kept for each KG and target, replaced by the next one, read back as it was written, and goes
// with the KG.
//
// [REQ-463]
func TestPgiTheStateOfTheCopyOfAKGIsKeptAndGoesWithTheKG(t *testing.T) {
	e := pgiOpen(t)
	kg := e.kg(t, 1)
	if _, ok, err := e.st.ExportState(e.ctx, kg.ID, "falkordb:a"); err != nil || ok {
		t.Fatalf("a KG that was not copied has no state: %v %v", ok, err)
	}
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	first := graph.ExportState{Loaded: true, Generation: 1, Seq: 7, OK: true, Full: true, Nodes: 5, Relations: 4, Graph: "praxium_main", At: at}
	if err := e.st.KeepExport(e.ctx, kg.ID, "falkordb:a", first); err != nil {
		t.Fatal(err)
	}
	if err := e.st.KeepExport(e.ctx, kg.ID, "falkordb:b", graph.ExportState{Graph: "other", Code: "falkordb_unreachable", At: at}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := e.st.ExportState(e.ctx, kg.ID, "falkordb:a")
	if err != nil || !ok || got != (graph.ExportState{Loaded: true, Generation: 1, Seq: 7, OK: true, Full: true, Nodes: 5, Relations: 4, Graph: "praxium_main", At: got.At}) || !got.At.Equal(at) {
		t.Fatalf("read back %+v %v %v", got, ok, err)
	}
	second := first
	second.Seq, second.Full, second.Nodes, second.Relations, second.Removed = 9, false, 1, 0, 2
	if err := e.st.KeepExport(e.ctx, kg.ID, "falkordb:a", second); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := e.st.ExportState(e.ctx, kg.ID, "falkordb:a"); got.Seq != 9 || got.Removed != 2 || got.Full {
		t.Fatalf("replaced %+v", got)
	}
	if b, ok, _ := e.st.ExportState(e.ctx, kg.ID, "falkordb:b"); !ok || b.OK || b.Code != "falkordb_unreachable" {
		t.Fatalf("a failure is kept with its code: %+v", b)
	}
	if n := e.count(t, `SELECT count(*) FROM kg_export_cursor`); n != 2 {
		t.Fatalf("%d rows", n)
	}
	e.exec(t, `DELETE FROM kg_catalog WHERE kg_id = $1`, kg.ID.String())
	if n := e.count(t, `SELECT count(*) FROM kg_export_cursor`); n != 0 {
		t.Fatalf("the rows must go with the KG, %d are left", n)
	}
	if err := e.st.KeepExport(e.ctx, kg.ID, "falkordb:a", first); err == nil {
		t.Fatal("a KG that is gone keeps no state")
	}
}
