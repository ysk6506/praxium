package pgingest

import (
	"slices"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The test of the definition set a run keeps (ADR-0156). Every helper it adds starts with rhs, and it declares no method.

// [REQ-795]
// A run opened with a definition set keeps its number and effective hash beside its record (migration 0014), in the transaction that opens
// it, and a reader is given them; a run opened without one keeps none, and a negative number is refused. The hash of the plans the run is
// held to (definition_set_hash of the record) stays what it was. The rows go with the run.
func TestRhsARunKeepsTheDefinitionSetItWasOpenedWith(t *testing.T) {
	e := pgiOpen(t)
	kg := e.kg(t, 1)
	rrqPut(t, e, kg, "src_a")
	rrqPut(t, e, kg, "src_b")
	if got := rrqColumns(t, e, pgschema.TableSyncRunDefinitions); !slices.Equal(got, pgschema.SyncRunDefinitionsColumns()) ||
		!slices.Equal(got, []string{"run_no", "definition_set_no", "definition_set_hash"}) {
		t.Fatalf("the table of the sets of the runs has the columns %v, the names say %v", got, pgschema.SyncRunDefinitionsColumns())
	}
	set, plans := kernel.HashBytes([]byte("rhs D-7")), kernel.HashBytes([]byte("rhs plans"))
	open := ingest.RunOpen{KG: kg.ID, Source: "src_a", DefinitionSet: plans, SetNo: 7, SetHash: set, Owner: "srv-a", Term: time.Minute}
	l, err := e.st.OpenRunAsked(e.ctx, open, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := rrqRead(t, e, l.No); r.SetNo != 7 || r.SetHash != set {
		t.Fatalf("the run as a reader sees it: D-%d %s", r.SetNo, r.SetHash)
	}
	if got := e.text(t, `SELECT encode(definition_set_hash, 'hex') FROM sync_run WHERE run_no = $1`, l.No); got != plans.String() {
		t.Errorf("the hash of the plans of the run is %s, not %s", got, plans)
	}
	plain, err := e.st.OpenRun(e.ctx, ingest.RunOpen{KG: kg.ID, Source: "src_b", Owner: "srv-a", Term: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if r := rrqRead(t, e, plain.No); r.SetNo != 0 || r.SetHash != (kernel.Hash{}) {
		t.Fatalf("a run opened without a set keeps D-%d %s", r.SetNo, r.SetHash)
	}
	open.SetNo, open.Source = -1, "src_c"
	if _, err := e.st.OpenRunAsked(e.ctx, open, nil); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a negative number of a set: %v", err)
	}
	e.exec(t, `DELETE FROM sync_run WHERE run_no = $1`, l.No)
	if n := e.count(t, `SELECT count(*) FROM sync_run_definitions`); n != 0 {
		t.Errorf("%d rows of the sets stay without their runs", n)
	}
}
