package query

import (
	"context"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/memstore"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The tests of the difference of two KG versions (REQ-130). The world is the one of the rig: 2 sites, 4 racks, 12 servers.

// diffWorld seals the world as the first version, changes it in six ways (a server gets another model, a new server is mounted,
// a server and its link go, the position of another mounted-in link changes) and seals the second version.
type diffWorld struct {
	*rig
	mem                              *memstore.Store
	v1, v2                           graph.Version
	changed, added, retired, moved   string
	addedLink, retiredLink, movedLnk string
}

// newMemRig is the rig over the in-memory store, which keeps history and so reads the versions (the scratch store reads the newest state only).
func newMemRig(t *testing.T, sensitive bool) (*rig, *memstore.Store) {
	t.Helper()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	if sensitive {
		fx.Reg = sensitiveRegistry(t, fx)
	}
	mem := memstore.New()
	r := &rig{t: t, ctx: context.Background(), fx: fx, reg: fx.Reg, clock: kernel.NewManualClock(epoch)}
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(5))
	if r.kg, err = graph.NewTestKG(r.ctx, mem, fx.Reg, ids, r.clock, graph.KGSpec{Name: "main-kg", Role: graph.RoleProduction}); err != nil {
		t.Fatal(err)
	}
	if r.a, err = graph.NewApplier(mem, fx.Reg, graph.NewTestKeyProvider("q"), r.clock, ids, graph.Options{Semantic: 1}); err != nil {
		t.Fatal(err)
	}
	if r.lease, err = r.a.Acquire(r.ctx, r.kg.ID); err != nil {
		t.Fatal(err)
	}
	if r.eng, err = New(mem, fx.Reg, r.clock); err != nil {
		t.Fatal(err)
	}
	return r, mem
}

func newDiffWorld(t *testing.T, sensitive bool) *diffWorld {
	t.Helper()
	r, mem := newMemRig(t, sensitive)
	r.world()
	w := &diffWorld{rig: r, mem: mem, v1: sealTheKG(r)}
	servers := r.mustFind(FindInput{ObjectType: "PhysicalServer"}).Data.Items
	if len(servers) < 4 {
		t.Fatalf("the world has %d servers", len(servers))
	}
	serial := func(i int) string { return strings.TrimPrefix(servers[i].DisplayName, "Server ") }
	racks := r.mustFind(FindInput{ObjectType: "Rack"}).Data.Items
	rack, err := kernel.ParseID[graph.ObjectKind](racks[0].ObjectID)
	if err != nil {
		t.Fatal(err)
	}
	mount := map[string]graph.LinkRow{}
	snap, err := mem.Snapshot(r.ctx, graph.ReadPoint{KG: r.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	links, err := snap.ScanLinks(r.ctx, graph.LinkID{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range links {
		mount[l.Src.String()] = l
	}
	obj := func(i int) graph.ObjectID { return r.fx.ServerID(serial(i)) }
	w.changed, w.retired, w.moved = servers[0].ObjectID, servers[1].ObjectID, servers[2].ObjectID
	newServer := r.fx.Server("NEW-DIFF-1", "M1")
	newID := r.fx.ServerID("NEW-DIFF-1")
	w.added = newID.String()
	w.addedLink = r.fx.MountedInID(newID, rack).String()
	w.retiredLink = mount[w.retired].ID.String()
	movedRow := mount[w.moved]
	w.movedLnk = movedRow.ID.String()
	b := graph.Batch{Kind: graph.BatchSync, SourceID: "fixture",
		Objects:       []graph.ObjectUpsert{r.fx.Server(serial(0), "M2"), newServer},
		Links:         []graph.LinkUpsert{r.fx.MountedIn(newID, rack, 7), r.fx.MountedIn(obj(2), movedRow.Dst, 40)},
		RetireObjects: []graph.ObjectID{obj(1)}, RetireLinks: []graph.LinkID{mount[w.retired].ID}}
	r.apply(b)
	w.v2 = sealTheKG(r)
	if w.v1.ID == w.v2.ID {
		t.Fatal("the change made no new version")
	}
	return w
}

func (w *diffWorld) diff(in DiffInput, f ReadFilter) (Answer[DiffData], error) {
	if in.KG == "" {
		in.Common = w.common()
	}
	if in.From == "" && in.To == "" {
		in.From, in.To = w.v1.ID.String(), w.v2.ID.String()
	}
	return w.eng.Diff(w.ctx, in, f)
}

func (w *diffWorld) mustDiff(in DiffInput) Answer[DiffData] {
	w.t.Helper()
	a, err := w.diff(in, AllowAll())
	if err != nil {
		w.t.Fatalf("diff: %v", err)
	}
	return a
}

func diffItem(t *testing.T, items []DiffItem, id string) DiffItem {
	t.Helper()
	for _, it := range items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("no item %s in %d items", id, len(items))
	return DiffItem{}
}

// [REQ-130]
// The difference of two versions names every object and link that was added, retired or changed, with the attributes that
// changed in a changed one, and counts them; a version against itself differs in nothing; the other way round swaps added and retired.
func TestDiffTheDifferenceOfTwoVersionsHasWhatWasAddedRetiredAndChanged(t *testing.T) {
	w := newDiffWorld(t, false)
	a := w.mustDiff(DiffInput{})
	want := DiffCounts{Objects: DiffCount{Added: 1, Changed: 1, Retired: 1}, Links: DiffCount{Added: 1, Changed: 1, Retired: 1}}
	if a.Data.Counts != want || len(a.Data.Items) != 6 || a.Meta.ResultComplete.Total != 6 {
		t.Fatalf("counts %+v, %d items: %s", a.Data.Counts, len(a.Data.Items), js(t, a.Data))
	}
	if a.Data.From.KGVersionID != w.v1.ID.String() || a.Data.To.ChangeSeq != w.v2.SealedSeq || a.Meta.AsOf.SealedVersion == nil || *a.Meta.AsOf.SealedVersion != w.v2.ID.String() {
		t.Fatalf("the versions: %+v %+v %+v", a.Data.From, a.Data.To, a.Meta.AsOf)
	}
	for id, change := range map[string]string{w.added: DiffAdded, w.retired: DiffRetired, w.changed: DiffChanged, w.addedLink: DiffAdded, w.retiredLink: DiffRetired, w.movedLnk: DiffChanged} {
		if it := diffItem(t, a.Data.Items, id); it.Change != change {
			t.Errorf("%s is %s, wanted %s", id, it.Change, change)
		}
	}
	model := diffItem(t, a.Data.Items, w.changed)
	if len(model.Attributes) != 1 || model.Attributes[0].Name != "model" || model.Attributes[0].Change != DiffChanged || model.Attributes[0].Before != "M1" || model.Attributes[0].After != "M2" {
		t.Errorf("the attribute that changed: %s", js(t, model))
	}
	moved := diffItem(t, a.Data.Items, w.movedLnk)
	if len(moved.Attributes) != 1 || moved.Attributes[0].Before != int64(model0(t, w)) || moved.Attributes[0].After != int64(40) || moved.Type != "MOUNTED_IN" {
		t.Errorf("the link that changed: %s", js(t, moved))
	}
	if same := w.mustDiff(DiffInput{To: w.v1.ID.String(), From: w.v1.ID.String()}); same.Meta.ResultComplete.Total != 0 || len(same.Data.Items) != 0 {
		t.Errorf("a version against itself: %s", js(t, same.Data))
	}
	back := w.mustDiff(DiffInput{From: w.v2.ID.String(), To: w.v1.ID.String()})
	if back.Data.Counts.Objects.Added != 1 || back.Data.Counts.Objects.Retired != 1 || diffItem(t, back.Data.Items, w.added).Change != DiffRetired {
		t.Errorf("the other way round: %s", js(t, back.Data.Counts))
	}
}

// model0 is the position the moved link had before the change.
func model0(t *testing.T, w *diffWorld) int64 {
	t.Helper()
	snap, err := w.mem.Snapshot(w.ctx, graph.ReadPoint{KG: w.kg.ID, Kind: graph.ReadVersion, Version: w.v1.ID})
	if err != nil {
		t.Fatal(err)
	}
	id, err := kernel.ParseID[graph.LinkKind](w.movedLnk)
	if err != nil {
		t.Fatal(err)
	}
	l, ok, err := snap.Link(w.ctx, id)
	if err != nil || !ok {
		t.Fatalf("the link in version 1: %v %v", ok, err)
	}
	return l.Attrs[graph.AttrMountPosition].Value.(int64)
}

// [REQ-130]
// The difference is read in pages: the pages put together are the whole, in the order of the answer, each with the cursor of the next;
// a cursor of another difference or of a changed KG is refused, and the filters narrow the answer and its counts.
func TestDiffPagesPutTogetherAreTheWholeAndFiltersNarrowIt(t *testing.T) {
	w := newDiffWorld(t, false)
	whole := w.mustDiff(DiffInput{})
	var got []string
	next := ""
	for pages := 0; ; pages++ {
		if pages > 6 {
			t.Fatal("the pages do not end")
		}
		in := DiffInput{Common: w.common(func(c *Common) { c.Limit, c.Cursor = 2, next })}
		a := w.mustDiff(in)
		for _, it := range a.Data.Items {
			got = append(got, it.ID)
		}
		if a.Meta.ResultComplete.Total != 6 || a.Data.Counts != whole.Data.Counts {
			t.Fatalf("a page counts %d, %+v", a.Meta.ResultComplete.Total, a.Data.Counts)
		}
		if a.Meta.ResultComplete.NextCursor == nil {
			break
		}
		next = *a.Meta.ResultComplete.NextCursor
	}
	if len(got) != 6 {
		t.Fatalf("the pages hold %d items", len(got))
	}
	for i, it := range whole.Data.Items {
		if got[i] != it.ID {
			t.Errorf("item %d of the pages is %s, of the whole %s", i, got[i], it.ID)
		}
	}
	if _, err := w.diff(DiffInput{Common: w.common(func(c *Common) { c.Cursor = next }), From: w.v2.ID.String(), To: w.v1.ID.String()}, AllowAll()); next != "" && codeOf(err) != CodeCursorInvalid {
		t.Errorf("a cursor of another difference: %v", err)
	}
	if only := w.mustDiff(DiffInput{Entity: DiffLink}); len(only.Data.Items) != 3 || only.Data.Counts.Objects != (DiffCount{}) {
		t.Errorf("links only: %s", js(t, only.Data))
	}
	if only := w.mustDiff(DiffInput{Changes: []string{DiffAdded}, Type: "PhysicalServer"}); len(only.Data.Items) != 1 || only.Data.Items[0].ID != w.added {
		t.Errorf("the added servers: %s", js(t, only.Data))
	}
	if sum := w.mustDiff(DiffInput{Common: w.common(func(c *Common) { c.Shape = ShapeSummary })}); len(sum.Data.Items) != 0 || sum.Data.Counts != whole.Data.Counts {
		t.Errorf("the summary: %s", js(t, sum.Data))
	}
}

// [REQ-130]
// A version that is not in the KG, and a request that names no versions or a filter that is wrong, are refused with their codes.
func TestDiffRefusesWhatItCannotRead(t *testing.T) {
	w := newDiffWorld(t, false)
	unknown := w.v1.ID.String()[:len(w.v1.ID.String())-1] + "0"
	if unknown == w.v1.ID.String() {
		unknown = w.v1.ID.String()[:len(w.v1.ID.String())-1] + "1"
	}
	_, err := w.diff(DiffInput{From: unknown, To: w.v2.ID.String()}, AllowAll())
	if codeOf(err) != CodeVersionNotFound || MissingVersionOf(err) != unknown {
		t.Errorf("a version that is not there: %v (%q)", err, MissingVersionOf(err))
	}
	for name, in := range map[string]DiffInput{
		"no from":     {To: w.v2.ID.String()},
		"no to":       {From: w.v1.ID.String()},
		"bad entity":  {From: w.v1.ID.String(), To: w.v2.ID.String(), Entity: "attribute"},
		"bad type":    {From: w.v1.ID.String(), To: w.v2.ID.String(), Type: "Nothing"},
		"bad change":  {From: w.v1.ID.String(), To: w.v2.ID.String(), Changes: []string{"moved"}},
		"a read time": {From: w.v1.ID.String(), To: w.v2.ID.String(), Common: w.common(func(c *Common) { c.KGVersionID = w.v1.ID.String() })},
	} {
		in.KG = "main"
		if in.Shape == "" {
			in.Shape = ShapeItems
		}
		if _, err := w.diff(in, AllowAll()); codeOf(err) != CodeInput {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// [REQ-130]
// What the caller may not read is not in the difference: an attribute above the cap is there as a change with no values, and the
// objects of a type outside the grants, and the links at them, are not counted or listed.
func TestDiffHidesWhatTheCallerMayNotRead(t *testing.T) {
	w := newDiffWorld(t, true)
	open := NewGrants(w.reg, true, Grant{Max: model.SensitivityOpen})
	a, err := w.diff(DiffInput{}, open)
	if err != nil {
		t.Fatal(err)
	}
	it := diffItem(t, a.Data.Items, w.changed)
	if len(it.Attributes) != 1 || !it.Attributes[0].Masked || it.Attributes[0].Before != nil || it.Attributes[0].After != nil {
		t.Errorf("the model above the cap: %s", js(t, it))
	}
	racks := NewGrants(w.reg, false, Grant{Types: []Selector{{Kind: "type", Ref: "Rack"}}})
	b, err := w.diff(DiffInput{}, racks)
	if err != nil {
		t.Fatal(err)
	}
	if b.Meta.ResultComplete.Total != 0 || len(b.Data.Items) != 0 || !b.Meta.Hidden.Reached {
		t.Errorf("a caller who sees racks only: %s %+v", js(t, b.Data), b.Meta.Hidden)
	}
}

// [REQ-130]
// An attribute that has a value in only one of the two states is added or removed, one whose value is the same but whose grade is
// not is flagged as a grade change, and one that is the same is left out.
func TestDiffAttributeChangesSayAddedRemovedAndGradeOnly(t *testing.T) {
	r := newRig(t, false)
	fact := func(v any) graph.Attr {
		return graph.Attr{Value: v, Grade: model.GradeFact, Basis: model.BasisConfigured}
	}
	assumed := graph.Attr{Value: "M1", Grade: model.GradeAssumed, Basis: model.BasisConfigured}
	old := map[int]graph.Attr{graph.AttrServerModel: fact("M1"), 59: fact(int64(1)), graph.AttrSiteAddress: fact("a")}
	now := map[int]graph.Attr{graph.AttrServerModel: assumed, 59: fact(int64(1)), 60: fact("x")}
	got := r.eng.attributeChanges(old, now, Decision{Visible: true, Cap: model.SensitivityConfidential})
	byName := map[string]DiffAttribute{}
	for _, a := range got {
		byName[a.Name] = a
	}
	if len(got) != 3 {
		t.Fatalf("the changes: %s", js(t, got))
	}
	if m := byName["model"]; m.Change != DiffChanged || !m.GradeChanged || m.BeforeGrade != "fact" || m.AfterGrade != "assumed" {
		t.Errorf("a grade only: %s", js(t, m))
	}
	removed := 0
	for _, a := range got {
		if a.Change == "removed" && a.After == nil && a.Before != nil {
			removed++
		}
	}
	if removed != 1 {
		t.Errorf("one attribute is removed: %s", js(t, got))
	}
}
