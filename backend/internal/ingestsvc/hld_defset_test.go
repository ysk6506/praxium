package ingestsvc_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// [REQ-794]
// The service makes the KG main with the effective hash of the definition set the server holds (ADR-0152): the store makes a KG only
// from the model of its set, and the store of a server gives the model of the set it holds, whose effective hash is not the hash of the
// registry once the set has items. The runs then write the KG with that set.
func TestHldTheServiceMakesMainWithTheSetTheServerHolds(t *testing.T) {
	pgconn.TestInParallel(t)
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	dsn := pgconn.NewMigratedTestDatabase(t)
	e := svcOn(t, dsn, reg)
	e.svcDefineSmall("src_h")
	set, err := kernel.ContentHash([]any{"hld", "a set with items"})
	if err != nil {
		t.Fatal(err)
	}
	base, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	if err != nil {
		t.Fatal(err)
	}
	held, err := pgstore.Open(e.ctx, pgstore.Config{DSN: dsn, Models: func(h kernel.Hash) (pgstore.SchemaModel, error) {
		m, err := base(h)
		m.DefinitionSet, m.DefinitionSetNo = set, 4
		return m, err
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	s, _ := e.svcService("srv-h", func(c *ingestsvc.Config) {
		c.KGs = held
		c.DefinitionSet = func() kernel.Hash { return set }
	})
	no, err := s.Start(e.ctx, graph.MainAlias, "src_h", nil)
	if err != nil {
		t.Fatal(err)
	}
	if done := e.svcAwait(no); done.err != nil {
		t.Fatalf("the run: %v", done.err)
	}
	kg, err := held.GetKG(e.ctx, graph.MainAlias)
	if err != nil || kg.DefinitionSetHash != set || kg.DefinitionSetHash == e.reg.Hash() {
		t.Fatalf("the KG main was made with %s (%v), want the effective hash %s", kg.DefinitionSetHash, err, set)
	}
}
