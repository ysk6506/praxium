package httpapi_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/url"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The tests of the versions of a KG and the difference of two of them over REST (REQ-130). The world is made up: two sites with
// racks and servers, a second version in which one server has another model, one is new and one (with its link) is gone.

type versionWorld struct {
	*harness
	v1, v2                  graph.Version
	changed, added, retired string
}

func newVersionWorld(t *testing.T) *versionWorld { return newVersionWorldWith(t, nil) }

// newVersionWorldWith is the world of the versions with an audit record on the server (nil is none).
func newVersionWorldWith(t *testing.T, audit access.AuditLog) *versionWorld {
	t.Helper()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(5))
	store := graph.NewScratchStore()
	kg, err := graph.NewTestKG(ctx, store, fx.Reg, ids, clock, graph.KGSpec{Name: "main-kg", Role: graph.RoleProduction})
	if err != nil {
		t.Fatal(err)
	}
	applier, err := graph.NewApplier(store, fx.Reg, graph.NewTestKeyProvider("h"), clock, ids, graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := applier.Acquire(ctx, kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	server, _ := fx.Reg.ObjectTypeByName("PhysicalServer")
	batch := fx.World(2, 2, 3)
	var servers []graph.ObjectUpsert
	for i := range batch.Objects {
		if o := &batch.Objects[i]; o.Type == server.ID {
			o.Attrs = map[int]graph.Attr{graph.AttrServerModel: {Value: "M1", Grade: model.GradeFact, Basis: model.BasisConfigured}}
			servers = append(servers, *o)
		}
	}
	if _, err := applier.Apply(ctx, kg.ID, lease, batch); err != nil {
		t.Fatal(err)
	}
	past := &versionSource{ScratchStore: store, past: map[graph.VersionID]*versionSnap{}}
	seal := func() graph.Version {
		res, err := applier.Seal(ctx, kg.ID, lease, graph.SealSync)
		if err != nil {
			t.Fatal(err)
		}
		past.keep(t, kg.ID, res.Version)
		return res.Version
	}
	w := &versionWorld{v1: seal()}
	idOf := func(u graph.ObjectUpsert) graph.ObjectID {
		id, err := graph.NewObjectID(u.Type, u.Key)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	changed, gone := servers[0], servers[1]
	changed.Attrs = map[int]graph.Attr{graph.AttrServerModel: {Value: "M2", Grade: model.GradeFact, Basis: model.BasisConfigured}}
	fresh := fx.Server("NEW-REST-1", "M1")
	var goneLinks []graph.LinkID
	for _, l := range batch.Links {
		if l.Src == idOf(gone) {
			id, err := graph.NewLinkID(l.Type, l.Src, l.Dst, l.Discriminator)
			if err != nil {
				t.Fatal(err)
			}
			goneLinks = append(goneLinks, id)
		}
	}
	change := graph.Batch{Kind: graph.BatchSync, SourceID: "fixture", Objects: []graph.ObjectUpsert{changed, fresh},
		RetireObjects: []graph.ObjectID{idOf(gone)}, RetireLinks: goneLinks}
	if _, err := applier.Apply(ctx, kg.ID, lease, change); err != nil {
		t.Fatal(err)
	}
	w.v2 = seal()
	w.changed, w.added, w.retired = idOf(changed).String(), idOf(fresh).String(), idOf(gone).String()
	engine, err := query.New(past, fx.Reg, clock)
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{
		Registry: fx.Reg, Authenticator: fixedAuthenticator{token: testToken, roles: []access.Role{access.RoleViewer}}, Clock: clock, IDs: kernel.NewSequentialIDs(),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test", Queries: engine, KGs: past, Audit: audit,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	w.harness = &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}
	return w
}

func (w *versionWorld) diffPath(from, to graph.Version, rest string) string {
	return "/v1/kgs/main/graph-versions/" + from.ID.String() + "/diff/" + to.ID.String() + rest
}

// [REQ-130]
// The versions of a KG are listed oldest first with what they were sealed from, and their difference is read over REST: what was
// added, changed and retired, the attribute that changed, the pages of it, the filters, and the refusals; every answer fits the contract.
func TestVersionsListAndDifferenceOverREST(t *testing.T) {
	w := newVersionWorld(t)
	validator := contractValidator(t)
	check := func(target, template string, status int) map[string]any {
		t.Helper()
		r := w.get(target)
		if r.status != status {
			t.Fatalf("%s: status %d, want %d: %s", target, r.status, status, r.body)
		}
		if err := validator.ValidateResponse("GET", template, r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		return r.json(t)
	}
	const list, diff = "/v1/kgs/{kg}/graph-versions", "/v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}"
	versions := check("/v1/kgs/main/graph-versions", list, 200)["data"].([]any)
	if len(versions) != 2 || versions[0].(map[string]any)["kg_version_id"] != w.v1.ID.String() || versions[1].(map[string]any)["previous_kg_version_id"] != w.v1.ID.String() ||
		versions[0].(map[string]any)["previous_kg_version_id"] != nil || versions[1].(map[string]any)["graph_hash"] != w.v2.GraphHash.String() {
		t.Fatalf("the versions: %v", versions)
	}
	check("/v1/kgs/main/graph-versions?limit=1", list, 200)
	check("/v1/kgs/nothing/graph-versions", list, 404)

	data := check(w.diffPath(w.v1, w.v2, ""), diff, 200)["data"].(map[string]any)
	counts := data["counts"].(map[string]any)["objects"].(map[string]any)
	items := data["items"].([]any)
	if counts["added"] != 1.0 || counts["changed"] != 1.0 || counts["retired"] != 1.0 || len(items) != 4 {
		t.Fatalf("the difference: %v", data)
	}
	byID := map[string]map[string]any{}
	for _, it := range items {
		byID[it.(map[string]any)["id"].(string)] = it.(map[string]any)
	}
	if byID[w.added]["change"] != "added" || byID[w.retired]["change"] != "retired" || byID[w.changed]["change"] != "changed" {
		t.Errorf("the changes: %v", items)
	}
	attr := byID[w.changed]["attributes"].([]any)[0].(map[string]any)
	if attr["name"] != "model" || attr["before"] != "M1" || attr["after"] != "M2" {
		t.Errorf("the attribute: %v", attr)
	}
	page := check(w.diffPath(w.v1, w.v2, "?limit=3"), diff, 200)
	cursor, _ := page["meta"].(map[string]any)["result_complete"].(map[string]any)["next_cursor"].(string)
	if len(page["data"].(map[string]any)["items"].([]any)) != 3 || cursor == "" {
		t.Fatalf("the first page: %v", page)
	}
	rest := check(w.diffPath(w.v1, w.v2, "?limit=3&cursor="+url.QueryEscape(cursor)), diff, 200)
	if len(rest["data"].(map[string]any)["items"].([]any)) != 1 {
		t.Errorf("the last page: %v", rest["data"])
	}
	only := check(w.diffPath(w.v1, w.v2, "?filter[change_kind][in]=added,retired&filter[entity][equals]=object"), diff, 200)
	if len(only["data"].(map[string]any)["items"].([]any)) != 2 {
		t.Errorf("the filter: %v", only["data"])
	}
	if sum := check(w.diffPath(w.v1, w.v2, "?shape=summary"), diff, 200)["data"].(map[string]any); sum["items"] != nil || sum["counts"] == nil {
		t.Errorf("the summary: %v", sum)
	}
	check(w.diffPath(w.v2, w.v1, ""), diff, 200)
	check("/v1/kgs/main/graph-versions/"+w.v1.ID.String()+"/diff/kv_00000000000000000000000000000009", diff, 404)
	check(w.diffPath(w.v1, w.v2, "?filter[entity][equals]=attribute"), diff, 422)
	check(w.diffPath(w.v1, w.v2, "?filter[hidden][equals]=x"), diff, 400)
}

// versionSource is the scratch store with the versions it sealed kept as they were, which the scratch store itself does not read
// (it holds the newest state only). Every helper and type of this file's addition starts with version.
type versionSource struct {
	*graph.ScratchStore
	past map[graph.VersionID]*versionSnap
}

// versionSnap is the rows of a KG at a sealed version.
type versionSnap struct {
	graph.Snapshot
	info    graph.SnapshotInfo
	objects []graph.ObjectRow
	links   []graph.LinkRow
}

func (s *versionSnap) Info() graph.SnapshotInfo { return s.info }

func (s *versionSnap) Object(_ context.Context, id graph.ObjectID) (graph.ObjectRow, bool, error) {
	for _, o := range s.objects {
		if o.ID == id {
			return o, true, nil
		}
	}
	return graph.ObjectRow{}, false, nil
}

func (s *versionSnap) ScanObjects(_ context.Context, after graph.ObjectID, limit int) ([]graph.ObjectRow, error) {
	var out []graph.ObjectRow
	for _, o := range s.objects {
		if len(out) < limit && (after.IsZero() || o.ID.String() > after.String()) {
			out = append(out, o)
		}
	}
	return out, nil
}

func (s *versionSnap) ScanLinks(_ context.Context, after graph.LinkID, limit int) ([]graph.LinkRow, error) {
	var out []graph.LinkRow
	for _, l := range s.links {
		if len(out) < limit && (after.IsZero() || l.ID.String() > after.String()) {
			out = append(out, l)
		}
	}
	return out, nil
}

// keep reads the whole KG as of its newest state, which is the version just sealed, and keeps it.
func (s *versionSource) keep(t *testing.T, kg graph.KGID, v graph.Version) {
	t.Helper()
	ctx := context.Background()
	snap, err := s.ScratchStore.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	kept := &versionSnap{info: graph.SnapshotInfo{KG: kg, Generation: v.Generation, Seq: v.SealedSeq, Version: v.ID, Volatile: graph.VolatileOmitted}}
	if kept.objects, err = snap.ScanObjects(ctx, graph.ObjectID{}, 1<<20); err != nil {
		t.Fatal(err)
	}
	if kept.links, err = snap.ScanLinks(ctx, graph.LinkID{}, 1<<20); err != nil {
		t.Fatal(err)
	}
	s.past[v.ID] = kept
}

// Snapshot reads a kept version from what was kept and anything else from the store.
func (s *versionSource) Snapshot(ctx context.Context, rp graph.ReadPoint) (graph.Snapshot, error) {
	if rp.Kind == graph.ReadVersion {
		if kept, ok := s.past[rp.Version]; ok {
			return kept, nil
		}
	}
	return s.ScratchStore.Snapshot(ctx, rp)
}
