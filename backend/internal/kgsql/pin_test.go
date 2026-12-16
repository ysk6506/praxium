package kgsql

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// seal seals the KG as it is and gives the id of the version.
func (r *rig) seal() string { return r.sealed().ID.String() }

// sealed seals the KG as it is and gives the version.
func (r *rig) sealed() graph.Version {
	r.t.Helper()
	ctx := context.Background()
	app, err := graph.NewApplier(r.store, r.reg, graph.NewTestKeyProvider("pin"), r.clock, kernel.NewRandomIDs(kernel.NewSeededRng(3)), graph.Options{Semantic: 1})
	if err != nil {
		r.t.Fatal(err)
	}
	lease, err := app.Acquire(ctx, r.kg.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = app.Release(ctx, lease) }()
	res, err := app.Seal(ctx, r.kg.ID, lease, graph.SealSync)
	if err != nil {
		r.t.Fatal(err)
	}
	return res.Version
}

// [REQ-129] [REQ-590] [REQ-237]
// A read pins to a change number or to a sealed version, and the answer says so: the point it was read at, the version, the generation. A point that
// is not there, a version that is not there and a generation that is not the KG's are refused with the codes of the catalogue.
func TestAReadPinsToAChangeNumberOrASealedVersionAndSaysWhereItRead(t *testing.T) {
	pgconn.TestInParallel(t) // its own database; the tests that time a wait stay alone (ADR-0247)
	r := newRig(t, 9, 500)
	ctx := context.Background()
	head := query.Common{KG: graph.MainAlias}
	now, err := r.rd.Find(ctx, everything, query.FindInput{Common: head})
	if err != nil {
		t.Fatal(err)
	}
	if now.Meta.AsOf.Pinned || now.Meta.AsOf.ChangeSeq != r.head || now.Meta.AsOf.SealedVersion != nil {
		t.Errorf("the head: %+v", now.Meta.AsOf)
	}
	seq := int64(1)
	early, err := r.rd.Find(ctx, everything, query.FindInput{Common: query.Common{KG: graph.MainAlias, ChangeSeq: &seq}})
	if err != nil {
		t.Fatal(err)
	}
	if !early.Meta.AsOf.Pinned || early.Meta.AsOf.ChangeSeq != 1 || early.Meta.ResultComplete.Total >= now.Meta.ResultComplete.Total {
		t.Errorf("a change number: %+v, %d of %d objects", early.Meta.AsOf, early.Meta.ResultComplete.Total, now.Meta.ResultComplete.Total)
	}
	version := r.seal()
	sealed, err := r.rd.Find(ctx, everything, query.FindInput{Common: query.Common{KG: graph.MainAlias, KGVersionID: version}})
	if err != nil {
		t.Fatal(err)
	}
	if !sealed.Meta.AsOf.Pinned || sealed.Meta.AsOf.SealedVersion == nil || *sealed.Meta.AsOf.SealedVersion != version || sealed.Meta.AsOf.ChangeSeq != r.head ||
		show(t, sealed.Data) != show(t, now.Data) {
		t.Errorf("a sealed version: %+v", sealed.Meta.AsOf)
	}
	for name, c := range map[string]struct {
		in   query.Common
		code kernel.Code
	}{
		"a point that is not there yet": {query.Common{KG: graph.MainAlias, ChangeSeq: ptr(r.head + 50)}, graph.CodeNotReadable},
		"a version that is not there":   {query.Common{KG: graph.MainAlias, KGVersionID: "kv_" + "00000000000000000000000000000009"}, query.CodeVersionNotFound},
		"another generation":            {query.Common{KG: graph.MainAlias, Generation: int64(now.Meta.AsOf.Generation) + 1}, graph.CodeGenerationChanged},
		"the KG that is not there":      {query.Common{KG: "kg_00000000000000000000000000000009"}, graph.CodeKGNotFound},
	} {
		if _, err := r.rd.Find(ctx, everything, query.FindInput{Common: c.in}); kernel.CodeOf(err) != c.code {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
	}
	if _, err := r.rd.Find(ctx, everything, query.FindInput{Common: query.Common{KG: graph.MainAlias, Generation: int64(now.Meta.AsOf.Generation)}}); err != nil {
		t.Errorf("the generation the KG is in: %v", err)
	}
}

func ptr[T any](v T) *T { return &v }

// [REQ-590] [REQ-250]
// A page of find goes on from the key of the last object it gave, and a cursor of another question is refused; the pages of a pinned read are of the
// one point, so they hold the same objects whatever has been written since.
func TestPagesOfAFindAreOfOnePointAndACursorOfAnotherQuestionIsRefused(t *testing.T) {
	pgconn.TestInParallel(t) // its own database; the tests that time a wait stay alone (ADR-0247)
	r := newRig(t, 9, 500)
	ctx := context.Background()
	in := query.FindInput{Common: query.Common{KG: graph.MainAlias, Limit: 7, Shape: "items"}}
	var ids []string
	for page := 0; page < 200; page++ {
		ans, err := r.rd.Find(ctx, everything, in)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range ans.Data.Items {
			ids = append(ids, it.ObjectID)
		}
		if ans.Meta.ResultComplete.NextCursor == nil {
			break
		}
		in.Cursor = *ans.Meta.ResultComplete.NextCursor
	}
	all, err := r.rd.Find(ctx, everything, query.FindInput{Common: query.Common{KG: graph.MainAlias, Shape: "items", Limit: 1000}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != len(all.Data.Items) || len(ids) < 14 {
		t.Fatalf("the pages hold %d objects, the whole read %d", len(ids), len(all.Data.Items))
	}
	seen := map[string]bool{}
	for i, id := range ids {
		if seen[id] || id != all.Data.Items[i].ObjectID {
			t.Fatalf("the pages are not the read cut in pieces at %d: %s", i, id)
		}
		seen[id] = true
	}
	first, err := r.rd.Find(ctx, everything, query.FindInput{Common: query.Common{KG: graph.MainAlias, Limit: 3, Shape: "items"}})
	if err != nil || first.Meta.ResultComplete.NextCursor == nil {
		t.Fatalf("a first page: %v", err)
	}
	other := query.FindInput{ObjectType: all.Data.Items[0].ObjectType, Common: query.Common{KG: graph.MainAlias, Limit: 3, Shape: "items", Cursor: *first.Meta.ResultComplete.NextCursor}}
	if _, err := r.rd.Find(ctx, everything, other); kernel.CodeOf(err) != query.CodeCursorInvalid {
		t.Errorf("a cursor of another question: %v", err)
	}
}

// [REQ-140] [REQ-589]
// An agent reads on its own channel: the same answer, with the limits of the agent's.
func TestAnAgentReadsTheSameAnswerOnItsOwnChannel(t *testing.T) {
	pgconn.TestInParallel(t) // its own database; the tests that time a wait stay alone (ADR-0247)
	r := newRig(t, 9, 500)
	ctx := context.Background()
	in := query.FindInput{Common: query.Common{KG: graph.MainAlias, Limit: 20, Shape: "items"}}
	person, err := r.rd.Find(ctx, everything, in)
	if err != nil {
		t.Fatal(err)
	}
	agent := everything
	agent.Agent = true
	got, err := r.rd.Find(ctx, agent, in)
	if err != nil {
		t.Fatal(err)
	}
	if show(t, person.Data) != show(t, got.Data) {
		t.Errorf("the answers differ: %s", around(show(t, person.Data), show(t, got.Data)))
	}
	var _ kgread.Reader = r.rd
}

// [REQ-131]
// The same records put in in the same order under the same definitions and the same semantic version make the same KG version: two KGs loaded from one
// world, in two databases, seal to one version id and one graph hash, and a read pinned to that version answers the same in both.
func TestTheSameInputMakesTheSameKGVersion(t *testing.T) {
	pgconn.TestInParallel(t) // its own database; the tests that time a wait stay alone (ADR-0247)
	a, b := newRig(t, 9, 500), newRig(t, 9, 500)
	if a.dsn == b.dsn {
		t.Fatal("the two KGs are in one database")
	}
	va, vb := a.sealed(), b.sealed()
	if va.ID != vb.ID || va.GraphHash != vb.GraphHash || va.InputDigest != vb.InputDigest || va.DefinitionSetHash != vb.DefinitionSetHash || va.SealedSeq != vb.SealedSeq || va.Rows != vb.Rows {
		t.Errorf("the versions differ:\n%+v\n%+v", va, vb)
	}
	ctx := context.Background()
	in := query.FindInput{Common: query.Common{KG: graph.MainAlias, KGVersionID: va.ID.String(), Shape: "items", Limit: 50}}
	fa, err := a.rd.Find(ctx, everything, in)
	if err != nil {
		t.Fatal(err)
	}
	fb, err := b.rd.Find(ctx, everything, in)
	if err != nil {
		t.Fatal(err)
	}
	if show(t, fa.Data) != show(t, fb.Data) {
		t.Errorf("the reads of the version differ: %s", around(show(t, fa.Data), show(t, fb.Data)))
	}
}
