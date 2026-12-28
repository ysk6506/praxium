package main

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// createOfHeld makes a KG with the set the server holds, which set gives (ADR-0265). When the server takes another set while the KG is
// made, the KG is made with that one: the store refuses a KG of a set it has no model of before it writes anything.
func createOfHeld(ctx context.Context, cat graph.Catalog, set func() kernel.Hash, kg graph.KG) (graph.KG, error) {
	for {
		kg.DefinitionSetHash = set()
		made, err := cat.CreateKG(ctx, kg)
		if kernel.CodeOf(err) != kernel.CodeInvalidValue || set() == kg.DefinitionSetHash {
			return made, err
		}
	}
}
