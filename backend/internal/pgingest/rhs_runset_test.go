package pgingest

import (
	"slices"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The tests of the definition set a run keeps and of the gate it gives way (ADR-0156). Every helper they add starts with rhs, and they
// declare no method.

// [REQ-795] [REQ-415]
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

// rhsOpenSet opens a run of the source with the set no (a zero hash keeps none) and gives its lease.
func rhsOpenSet(t *testing.T, e *pgiEnv, kg graph.KG, source string, no int64, hash kernel.Hash) ingest.RunLease {
	t.Helper()
	l, err := e.st.OpenRunAsked(e.ctx, ingest.RunOpen{KG: kg.ID, Source: source, SetNo: no, SetHash: hash, Owner: "srv-rhs", Term: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// rhsEnd ends the run as failed, which lets go of the gate of its KG.
func rhsEnd(t *testing.T, e *pgiEnv, l ingest.RunLease) {
	t.Helper()
	if err := e.st.EndRun(e.ctx, l, ingest.RunEnd{Stage: ingest.RunFailed, Class: ingest.EndConfig, Code: "rhs_test"}); err != nil {
		t.Fatal(err)
	}
}

// [REQ-795] [REQ-415]
// The gate of a KG goes to the runs of older definition sets first (ADR-0156): a run that keeps a set gives it way, as if it were taken, to
// a run of its KG that is not over and keeps an older set or none, and stays receiving; the older run takes it, and once that run is over
// the newer one does. A run that keeps no set gives way to nobody. So a run of a newer set never holds the gate while it waits for an
// older one, which waits for the gate.
func TestRhsTheGateOfAKGGoesToTheRunsOfOlderSetsFirst(t *testing.T) {
	e := pgiOpen(t)
	kg := e.kg(t, 1)
	for _, src := range []string{"src_a", "src_b", "src_c", "src_d"} {
		rrqPut(t, e, kg, src)
	}
	gate := func(what string, l ingest.RunLease, want kernel.Code) {
		t.Helper()
		err := e.st.AdvanceRun(e.ctx, l, ingest.RunReceiving, ingest.RunComputing)
		if kernel.CodeOf(err) != want || (want == "" && err != nil) {
			t.Fatalf("%s: %v, want %q", what, err, want)
		}
	}
	a := rhsOpenSet(t, e, kg, "src_a", 1, kernel.HashBytes([]byte("rhs D-1")))
	b := rhsOpenSet(t, e, kg, "src_b", 2, kernel.HashBytes([]byte("rhs D-2")))
	gate("a run of D-2 while one of D-1 is not over", b, ingest.CodeKGGateTaken)
	if r := rrqRead(t, e, b.No); r.Stage != ingest.RunReceiving {
		t.Fatalf("the run that gave way is %s", r.Stage)
	}
	gate("the run of D-1", a, "")
	rhsEnd(t, e, a)
	gate("the run of D-2 once the run of D-1 is over", b, "")
	rhsEnd(t, e, b)

	c := rhsOpenSet(t, e, kg, "src_c", 5, kernel.HashBytes([]byte("rhs D-5")))
	d := rhsOpenSet(t, e, kg, "src_d", 0, kernel.Hash{})
	gate("a run of D-5 while one that keeps no set is not over", c, ingest.CodeKGGateTaken)
	gate("a run that keeps no set", d, "")
	rhsEnd(t, e, d)
	gate("the run of D-5 once the other is over", c, "")
}
