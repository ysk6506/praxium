package kgsql

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The sort and the fields of find, the sort of neighbors and batch-get on the query executor give what the engine of the snapshots gives (ADR-0223). Every helper
// here starts with lcv.

// lcvPageBoth reads the pages of one find on the two engines, each by the cursor it gave, and holds each page of the one to the same page of the other.
func (r *rig) lcvPageBoth(what string, in query.FindInput, limit int) (pages, items int) {
	r.t.Helper()
	ctx := context.Background()
	a, b := in, in
	a.Limit, b.Limit = limit, limit
	for {
		x, errA := r.old.Find(ctx, a, query.AllowAll())
		y, errB := r.rd.Find(ctx, everything, b)
		if errA != nil || errB != nil {
			r.t.Errorf("%s: %v / %v", what, errA, why(errB))
			return pages, items
		}
		sx := show(r.t, x.Data) + show(r.t, x.Meta.ResultComplete.Total) + show(r.t, x.Meta.ResultComplete.NextCursor != nil)
		sy := show(r.t, y.Data) + show(r.t, y.Meta.ResultComplete.Total) + show(r.t, y.Meta.ResultComplete.NextCursor != nil)
		if sx != sy {
			r.t.Errorf("%s, page %d differs: %s", what, pages+1, around(sx, sy))
			return pages, items
		}
		pages++
		items += len(x.Data.Items)
		if x.Meta.ResultComplete.NextCursor == nil || pages > 200 {
			return pages, items
		}
		a.Cursor, b.Cursor = *x.Meta.ResultComplete.NextCursor, *y.Meta.ResultComplete.NextCursor
	}
}

// [REQ-1304] [REQ-1305] [REQ-1306]
func TestLcvTheSortAndTheFieldsOnTheExecutorGiveTheAnswersOfTheEngineOfTheSnapshots(t *testing.T) {
	pgconn.TestInParallel(t) // its own database; the tests that time a wait stay alone (ADR-0247)
	r := newRig(t, 9, 500)
	ctx := context.Background()
	common := query.Common{KG: "main", Shape: query.ShapeItems}
	first, err := r.old.Find(ctx, query.FindInput{Common: common, CountsByType: true}, query.AllowAll())
	if err != nil {
		t.Fatal(err)
	}
	sorts := [][]query.SortKey{
		{{Field: query.SortDisplayName}},
		{{Field: query.SortDisplayName, Desc: true}},
		{{Field: query.SortObjectID, Desc: true}},
		{{Field: query.SortObjectType}, {Field: query.SortDisplayName, Desc: true}},
	}
	compared := 0
	var someone query.FindItem
	for _, c := range first.Data.CountsByType[:3] {
		for _, keys := range sorts {
			in := query.FindInput{Common: common, ObjectType: c.ObjectType, Sort: keys}
			pages, items := r.lcvPageBoth(fmt.Sprintf("find %s sorted %v", c.ObjectType, keys), in, 7)
			if items != c.Count || pages != (c.Count+6)/7 {
				t.Errorf("%s %v: %d items in %d pages, the type has %d", c.ObjectType, keys, items, pages, c.Count)
			}
			compared++
		}
		ans, err := r.old.Find(ctx, query.FindInput{Common: common, ObjectType: c.ObjectType}, query.AllowAll())
		if err != nil {
			t.Fatal(err)
		}
		if someone.ObjectID == "" && len(ans.Data.Items) > 0 {
			someone = ans.Data.Items[0]
		}
	}
	// over every type at once
	r.lcvPageBoth("find all sorted by the type and the id", query.FindInput{Common: common, Sort: []query.SortKey{{Field: query.SortObjectType, Desc: true}, {Field: query.SortObjectID}}}, 50)
	// an attribute that is a key and a field: one the object holds as text
	get := query.GetInput{Common: common, ObjectID: someone.ObjectID, Include: []string{query.IncludeAttributes}}
	a, err := r.old.Get(ctx, get, query.AllowAll())
	if err != nil {
		t.Fatal(err)
	}
	attr := ""
	for _, at := range a.Data.Attributes {
		if _, isText := at.Value.(string); isText && !at.Masked && !at.Volatile && !at.Deprecated {
			attr = at.Name
			break
		}
	}
	if attr == "" {
		t.Fatalf("%s holds no attribute of text", someone.DisplayName)
	}
	for _, desc := range []bool{false, true} {
		in := query.FindInput{Common: common, ObjectType: someone.ObjectType, Sort: []query.SortKey{{Field: attr, Desc: desc}}, Fields: []string{attr, "display_name"}}
		r.lcvPageBoth(fmt.Sprintf("find sorted by %s %v with the field", attr, desc), in, 9)
		compared++
	}
	// an attribute that some type of the model lacks cannot be sorted over all the types: the first name (in the order of the names) that the type of
	// the objects has in the model and another type has not. The model gives it, so it does not depend on what the first objects hold.
	lone := ""
	declared := map[model.ObjectTypeID]map[string]bool{}
	for _, ot := range r.reg.ObjectTypes() {
		declared[ot.ID] = map[string]bool{}
		for _, name := range r.reg.PropertyNames(ot.ID) {
			declared[ot.ID][name] = true
		}
	}
	var names []string
	for _, ot := range r.reg.ObjectTypes() {
		if ot.Name == someone.ObjectType {
			names = r.reg.PropertyNames(ot.ID)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		for _, has := range declared {
			if !has[name] {
				lone = name
				break
			}
		}
		if lone != "" {
			break
		}
	}
	if lone == "" {
		t.Fatal("the types of the model have the same attributes, so none of them is the attribute of one type")
	}
	// the same refusals
	for what, in := range map[string]query.FindInput{
		"a sort that is none":       {ObjectType: someone.ObjectType, Sort: []query.SortKey{{Field: "no_such_attribute"}}},
		"an attribute of one type":  {Sort: []query.SortKey{{Field: lone}}},
		"a field that is none":      {ObjectType: someone.ObjectType, Fields: []string{"no_such_attribute"}},
		"four keys":                 {ObjectType: someone.ObjectType, Sort: []query.SortKey{{Field: query.SortObjectID}, {Field: query.SortDisplayName}, {Field: query.SortObjectType}, {Field: attr}}},
		"a field twice in the sort": {ObjectType: someone.ObjectType, Sort: []query.SortKey{{Field: attr}, {Field: attr, Desc: true}}},
		"too many fields":           {ObjectType: someone.ObjectType, Fields: strings.Split(strings.Repeat("a,", query.MaxFindFields+1), ",")},
	} {
		in.Common = common
		_, errA := r.old.Find(ctx, in, query.AllowAll())
		_, errB := r.rd.Find(ctx, everything, in)
		if errA == nil || errB == nil || kernel.CodeOf(errA) != kernel.CodeOf(errB) {
			t.Errorf("%s: the engine of the snapshots says %v, the reader says %v", what, errA, errB)
		}
	}
	// batch-get: the objects in the order of the ids, the id that is none, and an id twice
	gone := "obj_00000000000000000000000000000000"
	ids := []string{someone.ObjectID, gone, first.Data.Items[0].ObjectID, someone.ObjectID}
	bg := query.BatchGetInput{Common: common, ObjectIDs: ids, Include: []string{query.IncludeAttributes, query.IncludeIdentifiers, query.IncludeLinkCounts, query.IncludeEvidence}}
	if !r.same("batch-get",
		func() (string, error) {
			x, err := r.old.BatchGet(ctx, bg, query.AllowAll())
			return lcvBatch(t, x.Data), err
		},
		func() (string, error) { x, err := r.rd.BatchGet(ctx, everything, bg); return lcvBatch(t, x.Data), err }) {
		t.Error("batch-get")
	}
	// and each object of it is what get gives
	one, err := r.rd.BatchGet(ctx, everything, query.BatchGetInput{Common: common, ObjectIDs: []string{someone.ObjectID}, Include: bg.Include})
	if err != nil || len(one.Data.Items) != 1 {
		t.Fatalf("%v %+v", err, one.Data)
	}
	g, err := r.rd.Get(ctx, everything, query.GetInput{Common: common, ObjectID: someone.ObjectID, Include: bg.Include})
	if err != nil || gotten(t, g.Data) != gotten(t, one.Data.Items[0]) {
		t.Errorf("an object of batch-get is not the object of get: %v\n%s", err, around(gotten(t, g.Data), gotten(t, one.Data.Items[0])))
	}
	// neighbors by the name of the peer: the names come in the same order (the ties are told apart by the engines each their way). One step: from the second
	// step on, a link met from both its ends is told from the end each engine got to first (see walked), so the peers differ by design.
	for _, desc := range []bool{false, true} {
		in := query.NeighborsInput{Common: common, ObjectID: someone.ObjectID, Direction: "both", MaxSteps: 1, Sort: []query.SortKey{{Field: query.NeighborSortPeerName, Desc: desc}}}
		in.Limit = query.MaxLimit
		names := func(items []query.NeighborItem) string {
			var out []string
			for _, it := range items {
				out = append(out, it.PeerDisplayName)
			}
			return strings.Join(out, "|")
		}
		if !r.same(fmt.Sprintf("neighbors sorted by the peer name, falling %v", desc),
			func() (string, error) {
				x, err := r.old.Neighbors(ctx, in, query.AllowAll())
				return names(x.Data.Items), err
			},
			func() (string, error) { x, err := r.rd.Neighbors(ctx, everything, in); return names(x.Data.Items), err }) {
			t.Error("neighbors sort")
		}
		compared++
	}
	if compared < 15 {
		t.Fatalf("only %d answers were compared", compared)
	}
}

// lcvBatch is the body of an answer of batch-get: the objects as get gives them and the ids not found.
func lcvBatch(t *testing.T, d query.BatchGetData) string {
	var out []string
	for _, it := range d.Items {
		out = append(out, gotten(t, it))
	}
	return strings.Join(out, "\n") + "\nnot found: " + strings.Join(d.NotFound, ",")
}
