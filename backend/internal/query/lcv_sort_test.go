package query

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The sort and the fields of find, the sort of neighbors and batch-get (ADR-0223). Every helper starts with lcv.

// lcvPages reads every page of a find by its cursor and gives the display names in the order they came.
func lcvPages(r *rig, in FindInput, limit int) ([]string, int) {
	r.t.Helper()
	var all []string
	in.Common = r.common()
	in.Limit = limit
	for pages := 1; ; pages++ {
		a, err := r.find(in, AllowAll())
		if err != nil {
			r.t.Fatal(err)
		}
		all = append(all, names(a.Data.Items)...)
		if (a.Meta.ResultComplete.NextCursor != nil) != (len(all) < a.Meta.ResultComplete.Total) {
			r.t.Fatalf("the cursor %v and the total %d after %d", a.Meta.ResultComplete.NextCursor, a.Meta.ResultComplete.Total, len(all))
		}
		if a.Meta.ResultComplete.NextCursor == nil {
			return all, pages
		}
		in.Cursor = *a.Meta.ResultComplete.NextCursor
		if pages > 50 {
			r.t.Fatal("the pages do not end")
		}
	}
}

func lcvCode(err error) kernel.Code { return kernel.CodeOf(err) }

// [REQ-1304]
func TestLcvFindSortsByTheFieldsOfAnItemAndTheCursorKeepsTheOrder(t *testing.T) {
	r := newRig(t, false)
	r.world()
	in := FindInput{ObjectType: "PhysicalServer"}
	in.Sort = []SortKey{{Field: SortDisplayName, Desc: true}}
	whole, pages := lcvPages(r, in, 100)
	want := append([]string{}, whole...)
	sort.Sort(sort.Reverse(sort.StringSlice(want)))
	if len(whole) != 12 || !reflect.DeepEqual(whole, want) || pages != 1 {
		t.Fatalf("by name falling: %v", whole)
	}
	for _, limit := range []int{1, 5, 7} {
		got, pages := lcvPages(r, in, limit)
		if !reflect.DeepEqual(got, whole) || pages != (12+limit-1)/limit {
			t.Errorf("limit %d: %d pages, %v", limit, pages, got)
		}
	}
	in.Sort = []SortKey{{Field: SortObjectID}}
	byID := r.mustFind(FindInput{Common: r.common(), ObjectType: "PhysicalServer", Sort: in.Sort})
	ids := []string{}
	for _, it := range byID.Data.Items {
		ids = append(ids, it.ObjectID)
	}
	if !sort.StringsAreSorted(ids) {
		t.Errorf("by id: %v", ids)
	}
	// the type of the item, then the name falling: the types come in the order of their names
	mixed := r.mustFind(FindInput{Common: r.common(), Sort: []SortKey{{Field: SortObjectType}, {Field: SortDisplayName, Desc: true}}})
	types := []string{}
	for _, it := range mixed.Data.Items {
		types = append(types, it.ObjectType)
	}
	if !sort.StringsAreSorted(types) {
		t.Errorf("by type: %v", types)
	}
}

// [REQ-1304]
func TestLcvFindSortsByAnAttributeEveryChosenTypeHasAndRefusesTheRest(t *testing.T) {
	r := newRig(t, true)
	r.world()
	byAddress := r.mustFind(FindInput{Common: r.common(), ObjectType: "Site", Sort: []SortKey{{Field: "address", Desc: true}}})
	if got := names(byAddress.Data.Items); !reflect.DeepEqual(got, []string{"Site S01", "Site S00"}) {
		t.Errorf("by an attribute falling: %v", got)
	}
	all := AllowAll()
	for name, in := range map[string]FindInput{
		"an attribute not every type has": {Sort: []SortKey{{Field: "address"}}},
		"a field that is none":            {ObjectType: "Site", Sort: []SortKey{{Field: "colour"}}},
		"one key twice":                   {ObjectType: "Site", Sort: []SortKey{{Field: SortObjectID}, {Field: SortObjectID, Desc: true}}},
		"four keys":                       {ObjectType: "Site", Sort: []SortKey{{Field: SortObjectID}, {Field: SortDisplayName}, {Field: SortObjectType}, {Field: "address"}}},
	} {
		in.Common = r.common()
		if _, err := r.find(in, all); lcvCode(err) != CodeSortField {
			t.Errorf("%s: %v", name, err)
		}
	}
	// a value the caller may not read is not a key either: the order would tell it
	low := NewGrants(r.reg, true, Grant{Max: model.SensitivityOpen})
	if _, err := r.find(FindInput{Common: r.common(), ObjectType: "PhysicalServer", Sort: []SortKey{{Field: "model"}}}, low); lcvCode(err) != CodeHiddenFilter {
		t.Errorf("a sort by an attribute above the floor: %v", err)
	}
}

// [REQ-1305]
func TestLcvFindGivesTheAttributesOfFieldsAsGetDoesAndMasksWhatIsAboveTheCap(t *testing.T) {
	r := newRig(t, true)
	r.world()
	a := r.mustFind(FindInput{Common: r.common(func(c *Common) { c.Limit = 5 }), ObjectType: "Site", Fields: []string{"address", "display_name"}})
	if len(a.Data.Items) != 2 {
		t.Fatalf("items %v", a.Data.Items)
	}
	for _, it := range a.Data.Items {
		if len(it.Attributes) != 1 || it.Attributes[0].Name != "address" || it.Attributes[0].Value == nil || it.Attributes[0].Masked {
			t.Errorf("the attribute of %s: %+v", it.DisplayName, it.Attributes)
		}
	}
	plain := r.mustFind(FindInput{Common: r.common(), ObjectType: "Site"})
	if plain.Data.Items[0].Attributes != nil {
		t.Error("no fields, no attributes")
	}
	// above the cap of the caller the value is masked, as get masks it
	low := NewGrants(r.reg, true, Grant{Max: model.SensitivityOpen})
	masked, err := r.find(FindInput{Common: r.common(func(c *Common) { c.Limit = 3 }), ObjectType: "PhysicalServer", Fields: []string{"model"}}, low)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range masked.Data.Items {
		if len(it.Attributes) != 1 || !it.Attributes[0].Masked || it.Attributes[0].Value != nil {
			t.Errorf("a value above the cap: %+v", it.Attributes)
		}
	}
	for name, in := range map[string]FindInput{
		"a name no type has": {ObjectType: "Site", Fields: []string{"colour"}},
		"too many":           {ObjectType: "Site", Fields: strings.Split(strings.Repeat("address,", MaxFindFields+1), ",")},
	} {
		in.Common = r.common()
		if _, err := r.find(in, AllowAll()); lcvCode(err) != CodeFieldsUnknown {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// [REQ-1305] The four fields every item has are accepted and add nothing.
func TestLcvFindAcceptsTheBaseFieldsAmongTheFields(t *testing.T) {
	r := newRig(t, false)
	r.world()
	a := r.mustFind(FindInput{Common: r.common(), ObjectType: "Site", Fields: []string{"object_id", "display_name", "matched_on", "object_type"}})
	if len(a.Data.Items) != 2 || a.Data.Items[0].Attributes != nil {
		t.Errorf("%+v", a.Data.Items)
	}
}

// [REQ-1304]
func TestLcvNeighborsSortByTheFieldsOfALinkAndTheCursorKeepsTheOrder(t *testing.T) {
	r := newRig(t, false)
	r.world()
	rack := r.fx.RackID(r.fx.SiteID("S00"), "R00").String()
	in := NeighborsInput{ObjectID: rack, Sort: []SortKey{{Field: NeighborSortPeerName, Desc: true}}}
	whole := r.must(in, AllowAll())
	got := peerNamesInOrder(whole.Data.Items)
	want := append([]string{}, got...)
	sort.Sort(sort.Reverse(sort.StringSlice(want)))
	if len(got) != 4 || !reflect.DeepEqual(got, want) {
		t.Fatalf("by the name of the peer, falling: %v", got)
	}
	var paged []string
	in.Limit = 3
	for pages := 0; ; pages++ {
		a := r.must(in, AllowAll())
		paged = append(paged, peerNamesInOrder(a.Data.Items)...)
		if a.Meta.ResultComplete.NextCursor == nil {
			break
		}
		in.Cursor = *a.Meta.ResultComplete.NextCursor
		if pages > 10 {
			t.Fatal("the pages do not end")
		}
	}
	if !reflect.DeepEqual(paged, got) {
		t.Errorf("by threes: %v, whole %v", paged, got)
	}
	if _, err := r.neighbors(NeighborsInput{ObjectID: rack, Sort: []SortKey{{Field: "colour"}}}, AllowAll()); lcvCode(err) != CodeSortField {
		t.Errorf("a sort that is none: %v", err)
	}
}

func peerNamesInOrder(items []NeighborItem) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.PeerDisplayName)
	}
	return out
}

// [REQ-1306]
func TestLcvBatchGetReadsManyObjectsAndSaysWhichItDidNotFind(t *testing.T) {
	r := newRig(t, false)
	r.world()
	a, b := r.serverID("SN-000100"), r.serverID("SN-000101")
	gone := "obj_00000000000000000000000000000000"
	got, err := r.eng.BatchGet(r.ctx, BatchGetInput{Common: r.common(), ObjectIDs: []string{b, gone, a, b}, Include: []string{"attributes"}}, AllowAll())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Data.Items) != 2 || got.Data.Items[0].Object.ObjectID != b || got.Data.Items[1].Object.ObjectID != a ||
		!reflect.DeepEqual(got.Data.NotFound, []string{gone}) || got.Meta.ResultComplete.Returned != 2 {
		t.Fatalf("%+v", got.Data)
	}
	if len(got.Data.Items[0].Attributes) == 0 {
		t.Error("the include is read as get reads it")
	}
	// what the caller may not read is not told from what is not there
	racksOnly := NewGrants(r.reg, true, Grant{Types: []Selector{{Kind: "type", Ref: "Rack"}}})
	hidden, err := r.eng.BatchGet(r.ctx, BatchGetInput{Common: r.common(), ObjectIDs: []string{a}}, racksOnly)
	if err != nil || len(hidden.Data.Items) != 0 || !reflect.DeepEqual(hidden.Data.NotFound, []string{a}) {
		t.Errorf("a hidden object: %v %+v", err, hidden.Data)
	}
	// the count of the ids
	var many []string
	for i := 0; i <= MaxBatchGet; i++ {
		many = append(many, fmt.Sprintf("obj_%032d", i))
	}
	if _, err := r.eng.BatchGet(r.ctx, BatchGetInput{Common: r.common(), ObjectIDs: many}, AllowAll()); FieldOf(err) != "object_ids" {
		t.Errorf("more than %d ids: %v", MaxBatchGet, err)
	}
	for name, ids := range map[string][]string{"none": nil, "an empty id": {a, ""}} {
		if _, err := r.eng.BatchGet(r.ctx, BatchGetInput{Common: r.common(), ObjectIDs: ids}, AllowAll()); FieldOf(err) != "object_ids" {
			t.Errorf("%s: %v", name, err)
		}
	}
}
