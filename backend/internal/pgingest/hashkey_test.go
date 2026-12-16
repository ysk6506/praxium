package pgingest

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// A KG that has no generation has the first one, a new KG (nothing applied) is given the second at its first run, a KG that has rows is left
// as it is, and a move is made once and stays.
//
// [REQ-1601]
func TestHkkTheGenerationOfAKGStartsAtTheFirstAndAnEmptyKGIsGivenTheSecond(t *testing.T) {
	e, kg := pgiOpenKG(t)
	id := kg.ID
	got, err := e.st.HashKeyOf(e.ctx, id)
	if err != nil || got.Gen != graph.HashKeyLegacy {
		t.Fatalf("a KG without a row: %+v, %v", got, err)
	}
	if got, err = e.st.StartHashKey(e.ctx, id); err != nil || got.Gen != graph.HashKeyInstall {
		t.Fatalf("an empty KG was not given the second generation: %+v, %v", got, err)
	}
	if err = e.st.MoveHashKey(e.ctx, id, 99); err != nil {
		t.Fatal(err)
	}
	if got, _ = e.st.HashKeyOf(e.ctx, id); got.FromSeq != 0 {
		t.Errorf("a KG that has the second generation moved again, from %d", got.FromSeq)
	}
}

// [REQ-1601]
func TestHkkAKGWithAChangeKeepsTheFirstGenerationUntilItIsMoved(t *testing.T) {
	e, kg := pgiOpenKG(t)
	id := kg.ID
	e.exec(t, "UPDATE "+pgschema.TableRef(1, pgschema.TableHead)+" SET applied_seq = 5 WHERE id = 1")
	got, err := e.st.StartHashKey(e.ctx, id)
	if err != nil || got.Gen != graph.HashKeyLegacy {
		t.Fatalf("a KG that has changes was given %+v, %v", got, err)
	}
	if n := e.count(t, `SELECT count(*) FROM kg_hash_key`); n != 0 {
		t.Fatalf("%d rows were written for a KG left on the first generation", n)
	}
	if err = e.st.MoveHashKey(e.ctx, id, 6); err != nil {
		t.Fatal(err)
	}
	if got, err = e.st.HashKeyOf(e.ctx, id); err != nil || got.Gen != graph.HashKeyInstall || got.FromSeq != 6 {
		t.Fatalf("after the move: %+v, %v", got, err)
	}
	if err = e.st.MoveHashKey(e.ctx, id, 9); err != nil {
		t.Fatal(err)
	}
	if got, _ = e.st.HashKeyOf(e.ctx, id); got.FromSeq != 6 {
		t.Errorf("a second move changed the number to %d", got.FromSeq)
	}
}

// [REQ-1602]
func TestHkkTheTokenOfTheInstallationIsReadAndAKGOfTheNameIsNotFoundForAnUnknownOne(t *testing.T) {
	e, _ := pgiOpenKG(t)
	token, err := e.st.InstallToken(e.ctx)
	if err != nil || token == "" {
		t.Fatalf("token %q: %v", token, err)
	}
	unknown, perr := kernel.ParseID[graph.KGKind]("kg-00000000000000ff")
	if perr != nil {
		t.Fatal(perr)
	}
	if _, err = e.st.HashKeyOf(e.ctx, unknown); err == nil {
		t.Error("an unknown KG has a generation")
	}
}
