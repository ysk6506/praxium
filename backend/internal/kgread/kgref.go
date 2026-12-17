package kgread

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// KGRef is a KG as an answer names it (ADR-0253 decision 4): its id and the alias it answers to ("main" for the production KG, none for any other). Every answer that
// names a KG, in data or in meta, gives the id as `kg` and the alias as `kg_alias`, whatever the caller wrote to name it (an alias, a name or an id). This is the one
// place that turns what a caller or a record holds into those two values; no answer echoes the request.
type KGRef struct {
	ID    string
	Alias *string
}

// KGFinder is what finds a KG by any name it goes by: the source of the KGs of a server, or the store of a command that has no server.
type KGFinder interface {
	GetKG(ctx context.Context, ref string) (graph.KG, error)
}

// ResolveKG finds a KG by any name it goes by. A KG that cannot be found (a source that holds no KG, a KG that was removed after a record named it) is given as
// the reference it came with and no alias: the answer then says what the record says and does not invent a name.
func ResolveKG(ctx context.Context, src KGFinder, ref string) KGRef {
	if src == nil || ref == "" {
		return KGRef{ID: ref}
	}
	kg, err := src.GetKG(ctx, ref)
	if err != nil {
		return KGRef{ID: ref}
	}
	return KGRef{ID: kg.ID.String(), Alias: query.AliasOf(kg)}
}

// Fields are the two members of an answer that names the KG.
func (r KGRef) Fields() map[string]any { return map[string]any{"kg": r.ID, "kg_alias": r.AliasValue()} }

// AliasValue is the alias for an answer: the text, or nil (JSON null) for a KG that has none.
func (r KGRef) AliasValue() any {
	if r.Alias == nil {
		return nil
	}
	return *r.Alias
}

// Put writes the KG into an answer under key and key's alias member (kg and kg_alias, or checked_kg and checked_kg_alias).
func (r KGRef) Put(m map[string]any, key string) {
	m[key] = r.ID
	alias := "kg_alias"
	if key != "kg" {
		alias = key + "_alias"
	}
	m[alias] = r.AliasValue()
}

// KGRef names a KG the way an answer does: the id and the alias, whatever the caller wrote to name it.
func (s *Service) KGRef(ctx context.Context, ref string) KGRef { return ResolveKG(ctx, s.KGs, ref) }
