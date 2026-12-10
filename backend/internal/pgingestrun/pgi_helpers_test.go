package pgingestrun

import (
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"testing"
)

// pgiOpenKG is pgiOpen and the first KG of the standard model (pgiKG(t, 1)) made in it, as e.kg(t, 1) makes it: the database is a copy of a
// template that holds it (pgstore.NewTestDatabaseWithKG, ADR-0120), which saves the second or so that making the KG's tables takes.
func pgiOpenKG(t *testing.T) (*pgingestrig.PgiEnv, graph.KG) {
	t.Helper()
	pgingestrig.PgiParallel(t)
	dsn, kg := pgstore.NewTestDatabaseWithKG(t, true, pgingestrig.PgiKG(t, 1), "", nil)
	return pgingestrig.PgiOpenOn(t, dsn), kg
}
