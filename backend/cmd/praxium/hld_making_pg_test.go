package main

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// [REQ-793]
// A request that makes a KG names the set the server holds. While a following adds to the shapes of the KGs, and when the server takes
// the new set between the request reading the hash and the store making the KG, the KG is made all the same: the request is not wrong
// input. A duplicate decision is a new set, so this is met by a person who makes a KG right after a decision.
func TestHldAKGIsMadeWhileAFollowingBringsTheServerToAnotherSet(t *testing.T) {
	ctx := context.Background()
	dsn, _ := hldMainKG(t, "hld-making")
	d := modelWiring(t)
	base, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	if err != nil {
		t.Fatal(err)
	}
	first := hldRead(t, heldReader{d: d.deps, base: base})
	next := *first
	if next.setHash, err = kernel.ContentHash([]any{"hld", "making"}); err != nil {
		t.Fatal(err)
	}
	next.setNo, next.store.DefinitionSet, next.store.DefinitionSetNo = 1, next.setHash, 1
	h := &holder{}
	h.cur.Store(first)
	st, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn, Models: h.models})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	making := func(id, name string) graph.KG {
		return graph.KG{ID: hldKG(t, id), Name: name, Role: graph.RoleTest, State: graph.StateBuilding, CreatedAt: time.Unix(2000, 0)}
	}

	h.staged.Store(&next)
	made, err := createOfHeld(ctx, st, h.setHash, making("kg-00000000000000c1", "during"))
	if err != nil || made.DefinitionSetHash != first.setHash {
		t.Fatalf("while the shapes are added: %s %v, the server holds %s", made.DefinitionSetHash, err, first.setHash)
	}

	h.staged.Store(nil)
	h.cur.Store(&next)
	read := []kernel.Hash{first.setHash} // the hash the request read before the swap
	set := func() kernel.Hash {
		if len(read) > 0 {
			was := read[0]
			read = nil
			return was
		}
		return h.setHash()
	}
	made, err = createOfHeld(ctx, st, set, making("kg-00000000000000c2", "after"))
	if err != nil || made.DefinitionSetHash != next.setHash {
		t.Fatalf("after the swap: %s %v, the server holds %s", made.DefinitionSetHash, err, next.setHash)
	}
}
