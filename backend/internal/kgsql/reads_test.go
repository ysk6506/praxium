package kgsql

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// [REQ-186]
// What a read touched (ADR-0201) is the same whichever way the read was made: find, get and neighbors through the use case over the executor name the
// same types and attributes as the engine of the snapshots does, for the same questions at the same point.
func TestWhatARunOfTheExecutorTouchedIsWhatTheSnapshotsSay(t *testing.T) {
	pgconn.TestInParallel(t) // its own database; the tests that time a wait stay alone (ADR-0247)
	r := newRig(t, 9, 500)
	ctx := context.Background()
	viaSQL := &kgread.Service{Registry: r.reg, Reads: r.rd, KGs: r.store}
	viaSnapshots := &kgread.Service{Registry: r.reg, Queries: r.old, KGs: r.store}
	req := kgread.Request{Subject: access.Subject{ID: "ada", Roles: []access.Role{access.RoleViewer}}, Trace: "t", KG: graph.MainAlias}
	same := func(what string, a, b []access.TypeRead) {
		t.Helper()
		if len(a) == 0 || !reflect.DeepEqual(a, b) {
			t.Errorf("%s: the executor says %+v, the snapshots %+v", what, a, b)
		}
	}
	items, err := r.old.Find(ctx, query.FindInput{Common: query.Common{KG: graph.MainAlias, Shape: query.ShapeItems, Limit: 12}}, query.AllowAll())
	if err != nil || len(items.Data.Items) == 0 {
		t.Fatalf("objects: %v", err)
	}
	for _, typ := range []string{"Rack", "PhysicalServer", "Drive"} {
		body := `{"object_type":"` + typ + `","shape":"items","limit":5}`
		a, p := viaSQL.AskFind(ctx, req, strings.NewReader(body))
		b, q := viaSnapshots.AskFind(ctx, req, strings.NewReader(body))
		if p != nil || q != nil {
			t.Fatalf("find %s: %+v %+v", typ, p, q)
		}
		same("find "+typ, a.Reads, b.Reads)
	}
	for _, it := range items.Data.Items {
		body := `{"object_id":"` + it.ObjectID + `"}`
		a, p := viaSQL.AskGet(ctx, req, strings.NewReader(body))
		b, q := viaSnapshots.AskGet(ctx, req, strings.NewReader(body))
		if p != nil || q != nil {
			t.Fatalf("get %s: %+v %+v", it.ObjectID, p, q)
		}
		same("get "+it.ObjectID, a.Reads, b.Reads)
		body = `{"object_id":"` + it.ObjectID + `","max_steps":1,"shape":"items"}`
		a2, p := viaSQL.AskNeighbors(ctx, req, strings.NewReader(body))
		b2, q := viaSnapshots.AskNeighbors(ctx, req, strings.NewReader(body))
		if p != nil || q != nil {
			t.Fatalf("neighbors %s: %+v %+v", it.ObjectID, p, q)
		}
		same("neighbors "+it.ObjectID, sorted(a2.Reads), sorted(b2.Reads))
	}
}

func sorted(in []access.TypeRead) []access.TypeRead {
	out := append([]access.TypeRead(nil), in...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j].Type < out[i].Type {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
