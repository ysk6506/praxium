package readcheck

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/memstore"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The tests of the difference of two KG versions (REQ-130) over the in-memory store, which keeps history and so reads the versions.
// The world is the one of the rig: 2 sites, 4 racks, 12 servers. Every helper and type of this file starts with diff or dw.

// sealTheKG seals the KG as it is and returns the version.
func sealTheKG(r *rig) graph.Version {
	r.t.Helper()
	res, err := r.a.Seal(r.ctx, r.kg.ID, r.lease, graph.SealSync)
	if err != nil {
		r.t.Fatalf("seal: %v", err)
	}
	return res.Version
}

func js(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (r *rig) commonWith(opts ...func(*query.Common)) query.Common {
	c := r.common()
	for _, o := range opts {
		o(&c)
	}
	return c
}

// diffWorld seals the world as the first version, changes it in six ways (a server gets another model, a new server is mounted,
// a server and its link go, the position of another mounted-in link changes) and seals the second version.
type diffWorld struct {
	*rig
	mem                              *memstore.Store
	v1, v2                           graph.Version
	changed, added, retired, moved   string
	addedLink, retiredLink, movedLnk string
}

// newMemRig is the rig over the in-memory store, which keeps history and so reads the versions.
func newMemRig(t *testing.T, sensitive bool) (*rig, *memstore.Store) {
	t.Helper()
	r := newRig(t, false)
	if sensitive {
		defs := r.fx.Reg.Definitions().Clone()
		mark := func(props []model.Property) {
			for i := range props {
				switch props[i].AttrNo {
				case graph.AttrServerModel:
					props[i].Sensitivity = model.SensitivityRestricted
				case graph.AttrSiteAddress:
					props[i].Sensitivity = model.SensitivityConfidential
				}
			}
		}
		for i := range defs.ObjectTypes {
			mark(defs.ObjectTypes[i].Properties)
		}
		for i := range defs.Traits {
			mark(defs.Traits[i].Properties)
		}
		reg, err := model.NewRegistry(defs)
		if err != nil {
			t.Fatal(err)
		}
		r.fx.Reg = reg
		eng, err := query.New(r.store, reg, kernel.NewManualClock(epoch))
		if err != nil {
			t.Fatal(err)
		}
		r.eng = eng
	}
	return r, r.store
}

func newDiffWorld(t *testing.T, sensitive bool) *diffWorld {
	t.Helper()
	r, mem := newMemRig(t, sensitive)
	r.world()
	w := &diffWorld{rig: r, mem: mem, v1: sealTheKG(r)}
	servers := r.mustFind(query.FindInput{ObjectType: "PhysicalServer"}).Data.Items
	if len(servers) < 4 {
		t.Fatalf("the world has %d servers", len(servers))
	}
	serial := func(i int) string { return strings.TrimPrefix(servers[i].DisplayName, "Server ") }
	racks := r.mustFind(query.FindInput{ObjectType: "Rack"}).Data.Items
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

func (w *diffWorld) diff(in query.DiffInput, f query.ReadFilter) (query.Answer[query.DiffData], error) {
	if in.KG == "" {
		in.Common = w.common()
	}
	if in.From == "" && in.To == "" {
		in.From, in.To = w.v1.ID.String(), w.v2.ID.String()
	}
	return w.eng.Diff(w.ctx, in, f)
}

func (w *diffWorld) mustDiff(in query.DiffInput) query.Answer[query.DiffData] {
	w.t.Helper()
	a, err := w.diff(in, query.AllowAll())
	if err != nil {
		w.t.Fatalf("diff: %v", err)
	}
	return a
}

func diffItem(t *testing.T, items []query.DiffItem, id string) query.DiffItem {
	t.Helper()
	for _, it := range items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("no item %s in %d items", id, len(items))
	return query.DiffItem{}
}

// [REQ-130]
// The difference of two versions names every object and link that was added, retired or changed, with the attributes that
// changed in a changed one, and counts them; a version against itself differs in nothing; the other way round swaps added and retired.
func TestDiffTheDifferenceOfTwoVersionsHasWhatWasAddedRetiredAndChanged(t *testing.T) {
	w := newDiffWorld(t, false)
	a := w.mustDiff(query.DiffInput{})
	want := query.DiffCounts{Objects: query.DiffCount{Added: 1, Changed: 1, Retired: 1}, Links: query.DiffCount{Added: 1, Changed: 1, Retired: 1}}
	if a.Data.Counts != want || len(a.Data.Items) != 6 || a.Meta.ResultComplete.Total != 6 {
		t.Fatalf("counts %+v, %d items: %s", a.Data.Counts, len(a.Data.Items), js(t, a.Data))
	}
	if a.Data.From.KGVersionID != w.v1.ID.String() || a.Data.To.ChangeSeq != w.v2.SealedSeq || a.Meta.AsOf.SealedVersion == nil || *a.Meta.AsOf.SealedVersion != w.v2.ID.String() {
		t.Fatalf("the versions: %+v %+v %+v", a.Data.From, a.Data.To, a.Meta.AsOf)
	}
	for id, change := range map[string]string{w.added: query.DiffAdded, w.retired: query.DiffRetired, w.changed: query.DiffChanged, w.addedLink: query.DiffAdded, w.retiredLink: query.DiffRetired, w.movedLnk: query.DiffChanged} {
		if it := diffItem(t, a.Data.Items, id); it.Change != change {
			t.Errorf("%s is %s, wanted %s", id, it.Change, change)
		}
	}
	model := diffItem(t, a.Data.Items, w.changed)
	if len(model.Attributes) != 1 || model.Attributes[0].Name != "model" || model.Attributes[0].Change != query.DiffChanged || model.Attributes[0].Before != "M1" || model.Attributes[0].After != "M2" {
		t.Errorf("the attribute that changed: %s", js(t, model))
	}
	moved := diffItem(t, a.Data.Items, w.movedLnk)
	if len(moved.Attributes) != 1 || moved.Attributes[0].Before != int64(model0(t, w)) || moved.Attributes[0].After != int64(40) || moved.Type != "MOUNTED_IN" {
		t.Errorf("the link that changed: %s", js(t, moved))
	}
	if same := w.mustDiff(query.DiffInput{To: w.v1.ID.String(), From: w.v1.ID.String()}); same.Meta.ResultComplete.Total != 0 || len(same.Data.Items) != 0 {
		t.Errorf("a version against itself: %s", js(t, same.Data))
	}
	back := w.mustDiff(query.DiffInput{From: w.v2.ID.String(), To: w.v1.ID.String()})
	if back.Data.Counts.Objects.Added != 1 || back.Data.Counts.Objects.Retired != 1 || diffItem(t, back.Data.Items, w.added).Change != query.DiffRetired {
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
	whole := w.mustDiff(query.DiffInput{})
	var got []string
	next := ""
	for pages := 0; ; pages++ {
		if pages > 6 {
			t.Fatal("the pages do not end")
		}
		in := query.DiffInput{Common: w.commonWith(func(c *query.Common) { c.Limit, c.Cursor = 2, next })}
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
	if _, err := w.diff(query.DiffInput{Common: w.commonWith(func(c *query.Common) { c.Cursor = next }), From: w.v2.ID.String(), To: w.v1.ID.String()}, query.AllowAll()); next != "" && codeOf(err) != query.CodeCursorInvalid {
		t.Errorf("a cursor of another difference: %v", err)
	}
	if only := w.mustDiff(query.DiffInput{Entity: query.DiffLink}); len(only.Data.Items) != 3 || only.Data.Counts.Objects != (query.DiffCount{}) {
		t.Errorf("links only: %s", js(t, only.Data))
	}
	if only := w.mustDiff(query.DiffInput{Changes: []string{query.DiffAdded}, Type: "PhysicalServer"}); len(only.Data.Items) != 1 || only.Data.Items[0].ID != w.added {
		t.Errorf("the added servers: %s", js(t, only.Data))
	}
	if sum := w.mustDiff(query.DiffInput{Common: w.commonWith(func(c *query.Common) { c.Shape = query.ShapeSummary })}); len(sum.Data.Items) != 0 || sum.Data.Counts != whole.Data.Counts {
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
	_, err := w.diff(query.DiffInput{From: unknown, To: w.v2.ID.String()}, query.AllowAll())
	if codeOf(err) != query.CodeVersionNotFound || query.MissingVersionOf(err) != unknown {
		t.Errorf("a version that is not there: %v (%q)", err, query.MissingVersionOf(err))
	}
	for name, in := range map[string]query.DiffInput{
		"no from":     {To: w.v2.ID.String()},
		"no to":       {From: w.v1.ID.String()},
		"bad entity":  {From: w.v1.ID.String(), To: w.v2.ID.String(), Entity: "attribute"},
		"bad type":    {From: w.v1.ID.String(), To: w.v2.ID.String(), Type: "Nothing"},
		"bad change":  {From: w.v1.ID.String(), To: w.v2.ID.String(), Changes: []string{"moved"}},
		"a read time": {From: w.v1.ID.String(), To: w.v2.ID.String(), Common: w.commonWith(func(c *query.Common) { c.KGVersionID = w.v1.ID.String() })},
	} {
		in.KG = "main"
		if in.Shape == "" {
			in.Shape = query.ShapeItems
		}
		if _, err := w.diff(in, query.AllowAll()); codeOf(err) != query.CodeInput {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// [REQ-130]
// What the caller may not read is not in the difference: an attribute above the cap is there as a change with no values, and the
// objects of a type outside the grants, and the links at them, are not counted or listed.
func TestDiffHidesWhatTheCallerMayNotRead(t *testing.T) {
	w := newDiffWorld(t, true)
	open := query.NewGrants(w.fx.Reg, true, query.Grant{Max: model.SensitivityOpen})
	a, err := w.diff(query.DiffInput{}, open)
	if err != nil {
		t.Fatal(err)
	}
	it := diffItem(t, a.Data.Items, w.changed)
	if len(it.Attributes) != 1 || !it.Attributes[0].Masked || it.Attributes[0].Before != nil || it.Attributes[0].After != nil {
		t.Errorf("the model above the cap: %s", js(t, it))
	}
	racks := query.NewGrants(w.fx.Reg, false, query.Grant{Types: []query.Selector{{Kind: "type", Ref: "Rack"}}})
	b, err := w.diff(query.DiffInput{}, racks)
	if err != nil {
		t.Fatal(err)
	}
	if b.Meta.ResultComplete.Total != 0 || len(b.Data.Items) != 0 || !b.Meta.Hidden.Reached {
		t.Errorf("a caller who sees racks only: %s %+v", js(t, b.Data), b.Meta.Hidden)
	}
}
