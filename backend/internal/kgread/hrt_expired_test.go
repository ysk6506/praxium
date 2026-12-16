package kgread_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The answer to a read of a point the retention of the history has deleted (ADR-0240). The tests start with hrt.

// hrtStore is a store whose history is deleted up to a change number: a read of a number or of a version under it is refused as the store of PostgreSQL does.
type hrtStore struct {
	*graph.ScratchStore
	floor   int64
	at      time.Time
	expired graph.VersionID
}

func (s *hrtStore) Snapshot(ctx context.Context, rp graph.ReadPoint) (graph.Snapshot, error) {
	if rp.Kind == graph.ReadVersion && rp.Version == s.expired || rp.Kind == graph.ReadSeq && rp.Seq < s.floor {
		return nil, graph.NewHistoryGone("asked", s.floor, s.at)
	}
	return s.ScratchStore.Snapshot(ctx, rp)
}

// hrtWorld is a KG with two sealed versions, the first of which the retention has deleted.
func hrtWorld(t *testing.T) (*world, []graph.Version, *hrtStore) {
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
	app, err := graph.NewApplier(store, fx.Reg, graph.NewTestKeyProvider("h"), clock, ids, graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := app.Acquire(ctx, kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i, b := range []graph.Batch{fx.World(2, 2, 3), {Objects: []graph.ObjectUpsert{fx.Server("SN-000000", "M2")}}} {
		if _, err := app.Apply(ctx, kg.ID, lease, b); err != nil {
			t.Fatalf("apply %d: %v", i, err)
		}
		if _, err := app.Seal(ctx, kg.ID, lease, graph.SealSync); err != nil {
			t.Fatalf("seal %d: %v", i, err)
		}
	}
	vs, err := store.Versions(ctx, kg.ID)
	if err != nil || len(vs) != 2 {
		t.Fatalf("versions: %v %v", vs, err)
	}
	gone := &hrtStore{ScratchStore: store, floor: vs[1].SealedSeq, at: time.Date(2029, 12, 1, 8, 0, 0, 0, time.UTC), expired: vs[0].ID}
	engine, err := query.New(gone, fx.Reg, clock)
	if err != nil {
		t.Fatal(err)
	}
	reads := &scripted{}
	svc := &kgread.Service{Registry: fx.Reg, Reads: reads, KGs: gone, Queries: engine, Log: slog.New(slog.NewJSONHandler(&logBuf{}, nil))}
	return &world{svc: svc, fx: fx, reads: reads, store: store, clock: clock}, vs, gone
}

type logBuf struct{}

func (*logBuf) Write(p []byte) (int, error) { return len(p), nil }

// [REQ-1462] [REQ-1463]
// A caller that reads the KG whole is told the oldest change number it can read, and the time of it. A caller cut by type is told the time alone: the number
// counts the changes of objects it does not read, so it would say how much changed out of its sight. The answer is the code of its own, not "not yet".
func TestHrtTheAnswerToAPointThatIsGoneTellsTheOldestReadablePointByWhatTheCallerReads(t *testing.T) {
	w, vs, gone := hrtWorld(t)
	ctx := context.Background()
	err := graph.NewHistoryGone("5", gone.floor, gone.at)
	whole := w.svc.Refuse(w.req("main"), err)
	if whole == nil || whole.Code != "stale.history_expired" || whole.Params["oldest_readable_seq"] != gone.floor || whole.Params["oldest_readable_at"] != "2029-12-01T08:00:00Z" || whole.Params["requested"] != "5" {
		t.Fatalf("the answer to a caller that reads the KG whole: %+v", whole)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}}, access.GradeOpen)}})
	narrow := w.svc.Refuse(w.req("main"), err)
	if narrow == nil || narrow.Code != "stale.history_expired" || narrow.Params["oldest_readable_at"] != "2029-12-01T08:00:00Z" {
		t.Fatalf("the answer to a caller that reads one type: %+v", narrow)
	}
	if _, has := narrow.Params["oldest_readable_seq"]; has {
		t.Fatalf("the caller that reads one type is told the number of changes it cannot see: %+v", narrow.Params)
	}
	// the caller that reads one type asks for a time it is told is gone, and reads at a version that the list of versions gives (the time of a version is its seal)
	_, list, p := w.svc.Versions(ctx, w.req("main"))
	if p != nil || len(list) != 2 || list[1].SealedAt.IsZero() {
		t.Fatalf("the versions a caller that reads one type is given: %+v %+v", list, p)
	}
	_, p = w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"Rack","limit":5,"shape":"items","kg_version_id":"`+vs[0].ID.String()+`"}`))
	if p == nil || p.Code != "stale.history_expired" || p.Params["oldest_readable_at"] == nil || p.Params["oldest_readable_seq"] != nil {
		t.Fatalf("a read at the version that is gone: %+v", p)
	}
	ans, p := w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"Rack","limit":5,"shape":"items","kg_version_id":"`+list[1].ID.String()+`"}`))
	if p != nil || len(ans.Data.Items) == 0 {
		t.Fatalf("a read at the version that is kept: %+v %+v", p, ans.Data.Items)
	}
}

// [REQ-1462]
// The refusal of a store that says only that its history is gone (no number: the stores before the retention) is still the code it was, and a refusal with
// the number is the new one.
func TestHrtARefusalOfTheSqlReadIsTheSameCodeAsTheOneOfTheSnapshots(t *testing.T) {
	w, _, gone := hrtWorld(t)
	at := gone.at
	got := w.svc.Refuse(w.req("main"), &kgread.QueryRefused{Reason: "history_gone", Message: "gone", Floor: 7, FloorAt: at})
	if got == nil || got.Code != "stale.history_expired" || got.Params["oldest_readable_seq"] != int64(7) || got.Params["oldest_readable_at"] != "2029-12-01T08:00:00Z" {
		t.Fatalf("the refusal of a read over the query schema: %+v", got)
	}
	if p := w.svc.Refuse(w.req("main"), &kgread.QueryRefused{Reason: "history_gone", Message: "gone"}); p == nil || p.Code != "stale.since_too_old" {
		t.Fatalf("a refusal that tells no number: %+v", p)
	}
}
