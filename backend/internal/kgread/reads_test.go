package kgread_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/query"
)

func readOf(reads []access.TypeRead, typ string) (access.TypeRead, bool) {
	for _, r := range reads {
		if r.Type == typ {
			return r, true
		}
	}
	return access.TypeRead{}, false
}

// [REQ-186]
// A read says what it touched: find, the type it named and the types of the matches and the attributes its conditions name; get, the type and the
// attributes whose values came back; neighbors, the types at both ends. Names of the model, no value.
func TestAReadSaysWhatItTouched(t *testing.T) {
	w := newWorld(t)
	w.readsTheSnapshots(t) // the data of the world is read as it is: what a read touched is told from the answer, whichever reader gave it
	ctx := context.Background()
	found, p := w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"PhysicalServer","attributes":[{"name":"model","op":"equals","values":["M1"]},{"name":"no_such_here","op":"equals","values":["x"]}],"shape":"items","limit":3}`))
	if p != nil && p.Code != "invalid_input.filter_field_unknown" {
		t.Fatalf("find: %+v", p)
	}
	found, p = w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"PhysicalServer","attributes":[{"name":"model","op":"equals","values":["M1"]}],"shape":"items","limit":3}`))
	if p != nil {
		t.Fatalf("find: %+v", p)
	}
	if r, ok := readOf(found.Reads, "PhysicalServer"); !ok || !reflect.DeepEqual(r.Attributes, []string{"model"}) {
		t.Errorf("find reads: %+v", found.Reads)
	}
	ans, p := w.svc.AskGet(ctx, w.req("main"), body(`{"object_id":"`+found.Data.Items[0].ObjectID+`"}`))
	if p != nil {
		t.Fatalf("get: %+v", p)
	}
	r, ok := readOf(ans.Reads, "PhysicalServer")
	if !ok || len(r.Attributes) != len(ans.Data.Attributes) || len(r.Attributes) == 0 {
		t.Errorf("get reads the type and the attributes that came back: %+v of %d", ans.Reads, len(ans.Data.Attributes))
	}
	racks, p := w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"Rack","shape":"items","limit":1}`))
	if p != nil || len(racks.Data.Items) == 0 {
		t.Fatalf("a rack: %+v", p)
	}
	nb, p := w.svc.AskNeighbors(ctx, w.req("main"), body(`{"object_id":"`+racks.Data.Items[0].ObjectID+`","max_steps":1,"shape":"items"}`))
	if p != nil {
		t.Fatalf("neighbors: %+v", p)
	}
	if _, ok := readOf(nb.Reads, "Rack"); !ok || len(nb.Reads) < 2 {
		t.Errorf("neighbors read the object and its peers: %+v", nb.Reads)
	}
	if _, p = w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"NoSuchType"}`)); p == nil {
		t.Fatal("a refused read")
	}
}

// readsTheSnapshots makes the service read the world itself and not the script: the engine of the snapshots gives the answers, and the version history the
// flapping needs.
func (w *world) readsTheSnapshots(t *testing.T) {
	t.Helper()
	w.svc.Reads = nil
	w.withSnapshots(t)
}

// flapStore is the store of the world that gives a light change line.
type flapStore struct {
	*graph.ScratchStore
	lines []graph.LightChange
}

func (s flapStore) LightChanges(_ context.Context, _ graph.KGID, after int64, _ int) ([]graph.LightChange, error) {
	var out []graph.LightChange
	for _, l := range s.lines {
		if l.Seq > after {
			out = append(out, l)
		}
	}
	return out, nil
}

// [REQ-189]
// A state that turns over and over is found in the light change line of the KG: the objects and the flips are counted by type and attribute, a state that
// changed once or went A, B, C is not flapping, and the number of flips asked for is the bar.
func TestAStateThatTurnsOverAndOverIsFlapping(t *testing.T) {
	w := newWorld(t)
	w.readsTheSnapshots(t)
	ctx := context.Background()
	found, p := w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"PhysicalServer","shape":"items","limit":3}`))
	if p != nil || len(found.Data.Items) < 3 {
		t.Fatalf("servers: %+v", p)
	}
	obj := func(i int) graph.ObjectID {
		id, err := kernel.ParseID[graph.ObjectKind](found.Data.Items[i].ObjectID)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	var lines []graph.LightChange
	add := func(i int, marks ...string) {
		for n, m := range marks {
			lines = append(lines, graph.LightChange{Seq: int64(n + 1), Object: obj(i), AttrNo: graph.AttrServerPower, ValueMark: m})
		}
	}
	add(0, "on", "off", "on", "off", "on") // 3 flips
	add(1, "on", "off")                    // one change
	add(2, "on", "off", "standby", "on")   // changes,
	w.svc.KGs = flapStore{w.svc.KGs.(*graph.ScratchStore), lines}

	res, p := w.svc.Flapping(ctx, w.req("main"), query.FlappingInput{Changes: 100000, MinFlips: 2})
	if p != nil {
		t.Fatalf("flapping: %+v", p)
	}
	if res.Data.Flapping != 1 || len(res.Data.Groups) != 1 {
		t.Fatalf("one state flaps: %+v", res.Data)
	}
	g := res.Data.Groups[0]
	if g.ObjectType != "PhysicalServer" || g.Attribute == "" || g.Objects != 1 || g.Flips != 3 || len(g.Examples) != 1 || g.Examples[0] != found.Data.Items[0].ObjectID {
		t.Errorf("the group: %+v", g)
	}
	if res, _ = w.svc.Flapping(ctx, w.req("main"), query.FlappingInput{Changes: 100000, MinFlips: 4}); res.Data.Flapping != 0 || len(res.Data.Groups) != 0 {
		t.Errorf("four flips are asked for and there are three: %+v", res.Data)
	}
	if _, p = w.svc.Flapping(ctx, w.req("main"), query.FlappingInput{Changes: -4}); p == nil {
		t.Errorf("a window below one change is refused")
	}
	if _, p = w.svc.Flapping(ctx, w.req("no-such-kg"), query.FlappingInput{}); p == nil || p.Code != "not_found.resource" {
		t.Errorf("a KG that is not there: %+v", p)
	}
	plain := newWorld(t)
	plain.readsTheSnapshots(t)
	if _, p = plain.svc.Flapping(ctx, plain.req("main"), query.FlappingInput{}); p == nil || p.Code != "server.unavailable" {
		t.Errorf("a store with no light change line answers that it is unavailable: %+v", p)
	}
}
