package httpapi_test

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What the KG and the server say of the history the retention keeps (ADR-0240). Every name this file adds starts with hrt.

// hrtBounded is a store that has deleted its history up to the change number 3, as of a time.
type hrtBounded struct{ *graph.ScratchStore }

var hrtFloorAt = time.Date(2029, 12, 1, 8, 0, 0, 0, time.UTC)

func (hrtBounded) HistoryBounds(context.Context, graph.KGID) (graph.HistoryBounds, error) {
	return graph.HistoryBounds{Floor: 3, FloorAt: hrtFloorAt, FeedFloor: 3}, nil
}

func hrtWorld(t *testing.T, scope access.Scope) *kgWorld {
	t.Helper()
	at := time.Date(2030, 1, 2, 2, 0, 0, 0, time.UTC)
	store := &grStore{clock: kernel.NewManualClock(at.Add(time.Hour))}
	store.grants = append(store.grants, access.Grant{ID: "g-1", SubjectID: "test-user", SubjectKind: access.SubjectPerson, Role: access.RoleViewer, MaxGrade: access.GradeOpen,
		Scope: scope, GrantedBy: "root", GrantedAt: at})
	return buildKGWorld(t, kgOptions{grants: store, scopeKeys: true, wrap: func(s *graph.ScratchStore) httpapi.KGSource { return hrtBounded{s} }}, access.RoleViewer)
}

// [REQ-1463]
// The KG says the time of the oldest point that can be read to every caller that sees it, and its change number to a caller that reads the KG whole alone
// (the number counts the changes out of the sight of the others).
func TestHrtTheKGSaysTheOldestPointThatCanBeReadByWhatTheCallerReads(t *testing.T) {
	for name, c := range map[string]struct {
		scope access.Scope
		whole bool
	}{"whole": {access.Scope{}, true}, "by type": {access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}}, false}} {
		w := hrtWorld(t, c.scope)
		one := okJSON(t, w.get("/v1/kgs/main"))["data"].(map[string]any)
		list := okJSON(t, w.get("/v1/kgs"))["data"].([]any)
		if len(list) != 1 {
			t.Fatalf("%s: the list: %v", name, list)
		}
		for where, kg := range map[string]map[string]any{"the KG": one, "the list": list[0].(map[string]any)} {
			if kg["history_floor_at"] != "2029-12-01T08:00:00Z" {
				t.Errorf("%s, %s: the time of the floor: %v", name, where, kg["history_floor_at"])
			}
			if n, has := kg["history_floor"]; has != c.whole || (has && n != 3.0) {
				t.Errorf("%s, %s: the number of the floor: %v (told: %v, wanted %v)", name, where, n, has, c.whole)
			}
		}
	}
}

// hrtInfo says what the rounds of the retention did, as the server-info of a PostgreSQL server does.
type hrtInfo struct{ fakeInfo }

func (hrtInfo) Numbers(ctx context.Context) (httpapi.ServerNumbers, error) {
	n, _ := fakeInfo{}.Numbers(ctx)
	n.Retention = &httpapi.Retention{HistoryDays: 365, LightChangeDays: 7, KGs: []httpapi.KGRetention{{KG: "kg-1", Name: "main", HistoryFloor: 3, LightFloor: 9,
		HistoryFloorAt: hrtFloorAt, LastRunAt: hrtFloorAt, LastOKAt: hrtFloorAt, Removed: map[string]int64{"object_hist": 12}, RemovedTotal: 40}, {KG: "kg-2", Name: "idle"}}}
	return n, nil
}

// [REQ-1469]
func TestHrtTheServerInfoSaysHowLongTheHistoryIsKeptAndWhatTheRoundsDid(t *testing.T) {
	status, body := infoGet(t, func(c *httpapi.Config) { c.Info = hrtInfo{} }, access.RoleOperator)
	data, _ := body["data"].(map[string]any)
	ret, _ := data["history_retention"].(map[string]any)
	if status != 200 || ret["history_days"] != 365.0 || ret["light_change_days"] != 7.0 {
		t.Fatalf("%d %v", status, body)
	}
	kgs, _ := ret["kgs"].([]any)
	if len(kgs) != 2 {
		t.Fatalf("the KGs: %v", ret["kgs"])
	}
	main, idle := kgs[0].(map[string]any), kgs[1].(map[string]any)
	if main["history_floor"] != 3.0 || main["light_floor"] != 9.0 || main["history_floor_at"] != "2029-12-01T08:00:00Z" || main["removed_total"] != 40.0 || main["last_error"] != nil ||
		main["removed"].(map[string]any)["object_hist"] != 12.0 {
		t.Errorf("the KG that was cleaned: %v", main)
	}
	if idle["last_run_at"] != nil || idle["last_ok_at"] != nil || idle["history_floor_at"] != nil || idle["removed_total"] != 0.0 {
		t.Errorf("the KG no round has run on: %v", idle)
	}
	// a server whose store deletes nothing says nothing of it
	_, body = infoGet(t, func(c *httpapi.Config) { c.Info = fakeInfo{} }, access.RoleOperator)
	if _, has := body["data"].(map[string]any)["history_retention"]; has {
		t.Errorf("a store that deletes nothing says how long it keeps: %v", body)
	}
}
