package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/savedquery"
)

// The saved queries and the edge definitions as items of the definition store of a data folder (ADR-0195).

func dqDefs(t *testing.T) (*queryDefs, string) {
	t.Helper()
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	return &queryDefs{desk: &itemsDesk{dir: dir, d: d.deps}}, dir
}

const dqQuery = `{"id":"by-serial","title":"By serial","description":"One machine by its serial.","sql":"SELECT serial FROM machine WHERE serial = :serial","params":[{"name":"serial","type":"string","required":true}]}`
const dqEdge = `{"id":"next-machine","title":"Next machine","description":"A machine and the one after it.","sql":"SELECT a.id AS src, b.id AS dst FROM machine a JOIN machine b ON b.id = a.id + 1"}`

// [REQ-592] [REQ-600]
// A saved query and an edge definition are stored as items of the head under the ID the kind gives them, with who made them; a put over a revision that is
// not the head's, or over an item that is there when it must be new, is refused before anything is written; a removal makes a set without the item.
func TestQueryDefsStoreTheItemsOfTheTwoKinds(t *testing.T) {
	q, _ := dqDefs(t)
	ctx := context.Background()
	if items, err := q.Items(ctx, definitions.KindSavedQuery); err != nil || len(items) != 0 {
		t.Fatalf("a folder with no definitions: %v %v", items, err)
	}
	got, err := q.Put(ctx, []savedquery.DefChange{
		{Kind: definitions.KindSavedQuery, Name: "by-serial", Body: []byte(dqQuery), MustBeNew: true},
		{Kind: definitions.KindEdgeDefinition, Name: "next-machine", Body: []byte(dqEdge), MustBeNew: true},
	}, "ada", "save two")
	if err != nil {
		t.Fatal(err)
	}
	if it := got["by-serial"]; it.ItemID != "sq.by-serial" || it.RevNo != 1 || it.CreatedBy != "ada" || it.ContentHash == "" {
		t.Fatalf("the saved query item: %+v", it)
	}
	if it := got["next-machine"]; it.ItemID != "ed.next-machine" {
		t.Fatalf("the edge item: %+v", it)
	}
	if items, _ := q.Items(ctx, definitions.KindSavedQuery); len(items) != 1 || items[0].Name != "by-serial" {
		t.Fatalf("the kinds are listed apart: %+v", items)
	}
	if _, err := q.Put(ctx, []savedquery.DefChange{{Kind: definitions.KindSavedQuery, Name: "by-serial", Body: []byte(dqQuery), MustBeNew: true}}, "ada", ""); !errors.Is(err, savedquery.ErrItemExists) {
		t.Fatalf("a new one over an old one: %v", err)
	}
	next := strings.Replace(dqQuery, "One machine", "A machine", 1)
	if _, err := q.Put(ctx, []savedquery.DefChange{{Kind: definitions.KindSavedQuery, Name: "by-serial", Body: []byte(next), IfRev: 7}}, "grace", ""); !errors.Is(err, savedquery.ErrItemStale) {
		t.Fatalf("a revision that was not read: %v", err)
	}
	got, err = q.Put(ctx, []savedquery.DefChange{{Kind: definitions.KindSavedQuery, Name: "by-serial", Body: []byte(next), IfRev: 1}}, "grace", "a new description")
	if err != nil || got["by-serial"].RevNo != 2 || got["by-serial"].CreatedBy != "ada" || got["by-serial"].UpdatedBy != "grace" {
		t.Fatalf("a revision of the item: %+v %v", got, err)
	}
	if _, err := q.Put(ctx, []savedquery.DefChange{{Kind: definitions.KindSavedQuery, Name: "by-serial", Remove: true, IfRev: 2}}, "grace", ""); err != nil {
		t.Fatal(err)
	}
	if items, _ := q.Items(ctx, definitions.KindSavedQuery); len(items) != 0 {
		t.Fatalf("the item is gone: %+v", items)
	}
	if items, _ := q.Items(ctx, definitions.KindEdgeDefinition); len(items) != 1 {
		t.Fatalf("and the edge is not: %+v", items)
	}
}

// [REQ-592] [REQ-600]
// The merge of a set judges the documents of the two kinds: a saved query that is no good, a name of a tool that two queries make, an edge definition
// whose view would be the name of a view of the model, and a document that is not of the item it is in. Nothing is stored then.
func TestTheMergeJudgesTheDocumentsOfTheTwoKinds(t *testing.T) {
	q, _ := dqDefs(t)
	ctx := context.Background()
	bad := []savedquery.DefChange{
		{Kind: definitions.KindSavedQuery, Name: "wrong", Body: []byte(`{"id":"wrong","title":"","description":"x","sql":"DELETE FROM machine"}`)},
		{Kind: definitions.KindSavedQuery, Name: "two-words", Body: []byte(`{"id":"two-words","title":"T","description":"d","sql":"SELECT 1"}`)},
		{Kind: definitions.KindSavedQuery, Name: "two_words", Body: []byte(`{"id":"two_words","title":"T","description":"d","sql":"SELECT 2"}`)},
		{Kind: definitions.KindEdgeDefinition, Name: "object", Body: []byte(`{"id":"object","title":"T","description":"d","sql":"SELECT 1 AS src, 2 AS dst"}`)},
		{Kind: definitions.KindEdgeDefinition, Name: "other", Body: []byte(`{"id":"another","title":"T","description":"d","sql":"SELECT 1 AS src, 2 AS dst"}`)},
	}
	_, err := q.Put(ctx, bad, "ada", "all wrong")
	if err == nil {
		t.Fatal("a set of documents that are wrong was merged")
	}
	for _, want := range []string{"wrong", "same name of a tool", "common view", "its document says another"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if items, _ := q.Items(ctx, definitions.KindSavedQuery); len(items) != 0 {
		t.Fatalf("nothing was stored: %+v", items)
	}
}
