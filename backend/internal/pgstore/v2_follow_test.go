package pgstore

import (
	"context"
	"embed"
	"io/fs"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The test of the upgrade of a KG made from the first version of the standard model to the second (ADR-0243 decision B6). Its name starts
// with v2f so that it never meets a name of the other tests of this unit.

//go:embed testdata/standard_v1
var v2fStandardOne embed.FS

// v2fVersionOne is the first version of the standard model as the closed beta shipped it (the record of the model unit).
func v2fVersionOne(t *testing.T) SchemaModel {
	t.Helper()
	sub, err := fs.Sub(v2fStandardOne, "testdata/standard_v1")
	noErr(t, "the folder of version 1", err)
	defs, err := model.ReadDefinitions(sub)
	noErr(t, "the record of version 1", err)
	reg, err := model.NewRegistry(defs)
	noErr(t, "the registry of version 1", err)
	search, err := pgschema.DefaultSearchSet(reg)
	noErr(t, "the search set of version 1", err)
	return pxtLight(SchemaModel{Registry: reg, Search: search, WithStats: true})
}

// [REQ-1550]
// A KG made from version 1 is read by a server that holds version 2, which adds to the storage schema, moves the KG to its definitions
// and writes: the objects and links of version 1 are still there, and a type version 2 added can be written next to them.
func TestV2fAKGMadeFromVersionOneIsFollowedByVersionTwo(t *testing.T) {
	pxtParallel(t)
	ctx := context.Background()
	dsn := NewTestDatabase(t)
	one, two := v2fVersionOne(t), pxtLight(sxStandard(t, true))
	if one.Registry.Hash() == two.Registry.Hash() {
		t.Fatal("version 1 and version 2 have one hash")
	}
	fx, err := graph.NewFixture()
	noErr(t, "fixture", err)
	maker := pxtWriterOf(t, dsn, oiaFixed(one), one.Registry, 1)
	kg, err := maker.st.CreateKG(ctx, graph.KG{ID: sxKG(t, 1), Name: "v2f", Role: graph.RoleTest,
		DefinitionSetHash: one.Registry.Hash(), CreatedAt: time.Unix(1000, 0)})
	noErr(t, "make the KG", err)
	noErr(t, "the first load", maker.pxtWrite(t, kg.ID, fx.World(1, 1, 3)))
	before, err := maker.st.Snapshot(ctx, graph.ReadPoint{KG: kg.ID, Kind: graph.ReadLatest})
	noErr(t, "a read of version 1", err)

	next := pxtWriterOf(t, dsn, oiaFixed(two), two.Registry, 3)
	done, err := next.st.AdjustOldSchemas(ctx)
	if err != nil || len(done) != 1 || !done[0].Adjusted {
		t.Fatalf("the start of the server of version 2: %+v %v", done, err)
	}
	noErr(t, "the move", oiaAdopt(t, next, kg.ID, two))
	noErr(t, "a write of version 2", next.pxtWrite(t, kg.ID, graph.Batch{Objects: []graph.ObjectUpsert{fx.Server("SN-V2F-1", "M1")}}))
	after, err := next.st.Snapshot(ctx, graph.ReadPoint{KG: kg.ID, Kind: graph.ReadLatest})
	noErr(t, "a read of version 2", err)
	if before.Info().Seq >= after.Info().Seq {
		t.Fatalf("the head did not move: %d then %d", before.Info().Seq, after.Info().Seq)
	}
}
