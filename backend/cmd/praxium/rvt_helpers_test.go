package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// rvtMappingBody is a mapping whose one feed of the object type names the attributes. It is read by the parser of
// ingestion only; it is never compiled.
func rvtMappingBody(t *testing.T, objectType string, attrs ...string) json.RawMessage {
	t.Helper()
	m := ingest.Mapping{Feeds: []ingest.Feed{{ID: "f_used", Dataset: "ds_used", ObjectType: objectType, Basis: "declared", Identity: []ingest.IdentityMap{}}}}
	for _, a := range attrs {
		m.Feeds[0].Attributes = append(m.Feeds[0].Attributes, ingest.AttrMap{Attribute: a, Column: "c"})
	}
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// rvtUseThenDropIn records in the definitions that a mapping of a merged set named the attributes of the object type:
// one set puts a mapping item that names them and the next takes it out again, as a mapping that was later replaced.
// The head holds what it held before; the history holds the use.
func rvtUseThenDropIn(t *testing.T, svc *definitions.Service, objectType string, attrs ...string) {
	t.Helper()
	ctx := context.Background()
	head, _, err := svc.Head(ctx)
	if err != nil {
		t.Fatal(err)
	}
	put, err := svc.Apply(ctx, definitions.ApplyInput{ExpectHead: head.No, Actor: definitions.Actor{ID: "test"}, Changes: []definitions.Change{{
		Kind: ingest.ItemKindMapping, Name: "m_used_" + objectType, SchemaVersion: ingest.ItemSchemaVersion, Body: rvtMappingBody(t, objectType, attrs...)}}})
	if err != nil {
		t.Fatal(err)
	}
	items, err := svc.SetItems(ctx, put.Set.No)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, it := range items {
		if it.Kind == ingest.ItemKindMapping && it.Name == "m_used_"+objectType {
			id = it.ItemID
		}
	}
	if _, err := svc.Apply(ctx, definitions.ApplyInput{ExpectHead: put.Set.No, Actor: definitions.Actor{ID: "test"},
		Changes: []definitions.Change{{ItemID: id, Remove: true}}}); err != nil {
		t.Fatal(err)
	}
}

// rvtUseThenDrop is rvtUseThenDropIn on the definitions of a data folder.
func rvtUseThenDrop(t *testing.T, d wiring, dir, objectType string, attrs ...string) {
	t.Helper()
	st, err := openModelState(dir, false, d.deps)
	if err != nil {
		t.Fatal(err)
	}
	rvtUseThenDropIn(t, st.svc, objectType, attrs...)
}
