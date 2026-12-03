package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of what a server that follows the head of the definitions reads of the store (ADR-0152). Their names start with hld so that
// they never meet a name of the other tests of this unit.

// [REQ-791] [REQ-793]
// The refusal of a write is the judgement of a write of the server now, and its reason is read by a reader that does not know this unit;
// a KG whose shape conflicts with the model of a server that is ahead is left by its start as not an addition.
func TestHldTheWriteRefusalSaysWhetherTheServerMayWriteAndWhyNot(t *testing.T) {
	sxParallel(t) // its stores are on a database of its own (ADR-0159)
	ctx := context.Background()
	base, err := TestOnlyModelsWithoutQuerySchema()
	noErr(t, "the model of the tests", err)
	std, err := base(kernel.Hash{})
	noErr(t, "the standard model", err)
	dsn, kg := NewTestDatabaseWithKG(t, true, graph.KG{ID: sxKG(t, 0xd61), Name: "hld", Role: graph.RoleTest, DefinitionSetHash: std.Registry.Hash(),
		CreatedAt: time.Unix(1000, 0)}, "hld-refusal", nil)
	open := func(models ModelProvider) *Store {
		t.Helper()
		st, err := Open(ctx, Config{DSN: dsn, Models: models})
		noErr(t, "open", err)
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	same := open(base)
	noErr(t, "a write of the server of the model of the KG", same.WriteRefusal(ctx, kg.ID))
	if err := same.WriteRefusal(ctx, sxKG(t, 0xd62)); kernel.CodeOf(err) != graph.CodeKGNotFound {
		t.Fatalf("a KG that is not there: %v", err)
	}
	org := pxtOrgModelOn(t, std)
	org.DefinitionSetNo = 1
	err = open(oiaFixed(org)).WriteRefusal(ctx, kg.ID)
	var told interface{ MismatchReason() string }
	if !errors.As(err, &told) || told.MismatchReason() != ReasonFollowPending || MismatchReason(err) != ReasonFollowPending {
		t.Fatalf("a write of a server ahead of the shape: %v", err)
	}

	admin, err := sql.Open("postgres", dsn)
	noErr(t, "admin", err)
	defer func() { _ = admin.Close() }()
	_, err = admin.Exec(`UPDATE kg_schema_state SET manifest = jsonb_set(manifest, '{types,0,docs,0,kind}',
		CASE WHEN manifest#>>'{types,0,docs,0,kind}' = 'string' THEN '"integer"'::jsonb ELSE '"string"'::jsonb END)`)
	noErr(t, "a shape that conflicts", err)
	ahead := open(oiaFixed(org))
	done, err := ahead.AdjustOldSchemas(ctx)
	if err != nil || len(done) != 1 || done[0].Adjusted || !done[0].NotAdditive || done[0].Reason == "" {
		t.Fatalf("the start of a server ahead of a shape that conflicts: %+v %v", done, err)
	}
	if err := ahead.WriteRefusal(ctx, kg.ID); MismatchReason(err) != ReasonNotAdditive {
		t.Fatalf("a write to a KG whose shape conflicts: %v", err)
	}
}
