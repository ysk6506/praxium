package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/savedquery"
)

// The observability of the server over a real data folder (ADR-0203): the objectives are items of its definition store, the sources give their schedule, and
// the signals of a run are kept from the record the service of the runs tells. The names are made up.

const obGood = `{"id":"racks-named","target":{"kind":"object_type","id":"PhysicalServer"},"kind":"fill_rate","threshold":{"min":0.9},"severity":"warning"}`

// obStore puts objectives into the definition store the way a merged change does, as test setup: the desk of the saved queries refuses them. A source and a
// mapping that make the physical servers come with them, because what an objective is about has to be in the definitions of the set (ADR-0219).
func obStore(t *testing.T, q *queryDefs, items map[string]string) error {
	t.Helper()
	have, _ := q.Items(context.Background(), ingest.ItemKindSource)
	st, unlock, err := q.desk.lockedState()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	var changes []definitions.Change
	if len(have) == 0 {
		changes = append(changes,
			definitions.Change{Kind: ingest.ItemKindSource, Name: "src_a", SchemaVersion: ingest.ItemSchemaVersion, Body: []byte(impSource("src_a", "ds_a"))},
			definitions.Change{Kind: ingest.ItemKindMapping, Name: "src_a", SchemaVersion: ingest.ItemSchemaVersion, Body: []byte(impMapping("src_a", impFeed("f_a", "ds_a")))})
	}
	for name, body := range items {
		changes = append(changes, definitions.Change{ItemID: definitions.ObjectiveItemPrefix + name, Kind: definitions.KindObjective, Name: name, SchemaVersion: 1, Body: []byte(body)})
	}
	_, err = proposeOnce(context.Background(), st, q.desk.d.clock, oneShot{command: "test objectives", origin: definitions.OriginChange, actor: definitions.Actor{ID: "ada"},
		message: "an objective", changes: changes, check: setCheck{st: st}})
	return err
}

func obFolder(t *testing.T) (*queryDefs, observeDefs) {
	t.Helper()
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	desk := &itemsDesk{dir: dir, d: d.deps}
	return &queryDefs{desk: desk}, observeDefs{desk: desk, holds: func(id string) bool { return id == "src_held" }, log: slog.New(slog.DiscardHandler)}
}

// [REQ-182] an objective is an item of the definition store under the id of its kind, and the observability reads the objectives of the head.
func TestObjectivesAreItemsOfTheDefinitionStore(t *testing.T) {
	q, defs := obFolder(t)
	ctx := context.Background()
	if objs, err := defs.Objectives(ctx); err != nil || len(objs) != 0 {
		t.Fatalf("a folder with no definitions: %v %v", objs, err)
	}
	if err := obStore(t, q, map[string]string{"racks-named": obGood}); err != nil {
		t.Fatal(err)
	}
	if items, err := q.Items(ctx, definitions.KindObjective); err != nil || len(items) != 1 || items[0].ItemID != "ob.racks-named" || items[0].RevNo != 1 {
		t.Fatalf("the item: %+v %v", items, err)
	}
	objs, err := defs.Objectives(ctx)
	if err != nil || len(objs) != 1 || objs[0].ID != "racks-named" || objs[0].Kind != observe.ObjFillRate || objs[0].MissAllowed != observe.DefaultAllowedMiss {
		t.Fatalf("the objectives of the head: %+v %v", objs, err)
	}
	if items, _ := q.Items(ctx, definitions.KindSavedQuery); len(items) != 0 {
		t.Errorf("the kinds are listed apart: %+v", items)
	}
	// a document that is not an objective is refused when the change is merged, so the head holds none
	if err := obStore(t, q, map[string]string{"broken": `{"id":"broken","kind":"speed"}`}); err == nil ||
		!strings.Contains(err.Error(), "the objective broken/kind") {
		t.Fatalf("a document of no objective was stored: %v", err)
	}
	if objs, err := defs.Objectives(ctx); err != nil || len(objs) != 1 {
		t.Fatalf("the objectives of the head after the refusal: %+v %v", objs, err)
	}
}

// [REQ-182] the desk of the saved queries stores a change under the approval of its author alone, so it keeps no objective: an objective is stored by a change
// that another party approves.
func TestTheDeskOfTheSavedQueriesRefusesObjectives(t *testing.T) {
	q, defs := obFolder(t)
	ctx := context.Background()
	if _, err := q.Put(ctx, []savedquery.DefChange{{Kind: definitions.KindObjective, Name: "racks-named", Body: []byte(obGood), MustBeNew: true}}, "ada", "a try"); err == nil {
		t.Fatal("an objective was stored under the approval of its author alone")
	}
	// nor does the save of the items over REST, which is under the same approval, take one
	_, err := q.desk.Apply(ctx, httpapi.ItemsInput{Items: []httpapi.ItemInput{{Kind: definitions.KindObjective, Name: "racks-named", Body: json.RawMessage(obGood)}}}, httpapi.ItemsWho{ID: "ada"})
	if !errors.As(err, new(*httpapi.ItemsInvalid)) {
		t.Fatalf("the save of the items took an objective: %v", err)
	}
	if objs, err := defs.Objectives(ctx); err != nil || len(objs) != 0 {
		t.Fatalf("the head holds an objective: %+v %v", objs, err)
	}
}

// [REQ-182] the check of a change judges the document of an objective, and its id is the name of the item.
func TestTheCheckOfAChangeJudgesObjectives(t *testing.T) {
	ok := definitions.ResolvedItem{ItemID: "ob.racks-named", Kind: definitions.KindObjective, Name: "racks-named", Body: []byte(obGood)}
	if ps := objectiveProblems(ok); len(ps) != 0 {
		t.Errorf("a good one: %+v", ps)
	}
	renamed := ok
	renamed.Name = "other"
	if ps := objectiveProblems(renamed); len(ps) != 1 {
		t.Errorf("an id that is not the name of the item: %+v", ps)
	}
	bad := ok
	bad.Body = []byte(`{"id":"racks-named","target":{"kind":"feed","id":"f"},"kind":"fill_rate","threshold":{"min":7}}`)
	if ps := objectiveProblems(bad); len(ps) < 2 {
		t.Errorf("a target of the wrong kind and a bound out of range: %+v", ps)
	}
	if got := belongingOf(definitions.BranchEntry{Kind: definitions.KindObjective, Name: "racks-named"}); !got.WholeScopeOnly {
		t.Errorf("what it belongs to: %+v", got)
	}
}

// [REQ-181] the sources give their schedule and whether they are stopped: disabled in the definition or put on hold.
func TestSourcesGiveTheirScheduleAndWhetherTheyAreStopped(t *testing.T) {
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	desk := &itemsDesk{dir: dir, d: d.deps}
	held := map[string]bool{}
	defs := observeDefs{desk: desk, holds: func(id string) bool { return held[id] }, log: slog.New(slog.DiscardHandler)}
	ctx := context.Background()
	if got, err := defs.Sources(ctx); err != nil || len(got) != 0 {
		t.Fatalf("no sources: %+v %v", got, err)
	}
	every := strings.Replace(impSource("src_a", "ds_a"), `"adapter":"file",`, `"adapter":"file","schedule":{"every":"6h"},`, 1)
	off := strings.Replace(impSource("src_b", "ds_b"), `"adapter":"file",`, `"adapter":"file","disabled":true,`, 1)
	in := httpapi.ItemsInput{Message: "two sources", Items: []httpapi.ItemInput{{Kind: "source", Name: "src_a", Body: json.RawMessage(every)}, {Kind: "source", Name: "src_b", Body: json.RawMessage(off)}}}
	if _, err := desk.Apply(ctx, in, httpapi.ItemsWho{ID: "ada", AllowConnection: true}); err != nil {
		t.Fatal(err)
	}
	held["src_a"] = true
	got, err := defs.Sources(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if a := got[0]; a.ID != "src_a" || a.Every != 6*time.Hour || !a.Paused {
		t.Errorf("a scheduled source on hold: %+v", a)
	}
	if b := got[1]; b.ID != "src_b" || b.Every != 0 || !b.Paused {
		t.Errorf("a disabled source: %+v", b)
	}
	if g, err := defs.Lineage(ctx); err != nil || g == nil {
		t.Errorf("the lineage: %v %v", g, err)
	}
}

// [REQ-180] [REQ-181] a run that the service tells is kept as signals and the KG is asked to be judged; a run with no signal is told to nobody twice.
func TestARunThatIsToldIsKeptAsSignals(t *testing.T) {
	ctx := context.Background()
	kg, err := kernel.ParseID[graph.KGKind]("kg-test-1")
	if err != nil {
		t.Fatal(err)
	}
	st := observe.NewMem()
	o := &observeDesk{svc: observe.New(observe.Config{Store: st, Clock: kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))}), log: slog.New(slog.DiscardHandler),
		base: ctx, pending: map[string]bool{}, wake: make(chan struct{}, 1)}
	start := time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)
	o.changed(ingestsvc.RunChange{Run: 7, KG: kg, Source: "src_a", End: ingest.RunEnd{Stage: ingest.RunSucceeded}, Started: start, Ended: start.Add(90 * time.Second), Set: 2})
	got, err := st.Signals(ctx, observe.SignalQuery{KG: kg.String(), Metrics: []string{observe.MRunResult, observe.MRunDuration}})
	if err != nil || len(got) != 2 {
		t.Fatalf("the signals of the run: %+v %v", got, err)
	}
	for _, s := range got {
		if s.Metric == observe.MRunDuration && s.Value != 90 {
			t.Errorf("the duration: %+v", s)
		}
	}
	if !o.pending[kg.String()] {
		t.Errorf("the KG is to be judged: %+v", o.pending)
	}
	// a run that is not at an end gives nothing and asks for nothing
	o.pending = map[string]bool{}
	o.changed(ingestsvc.RunChange{Run: 8, KG: kg, Source: "src_a"})
	if len(o.pending) != 0 {
		t.Errorf("a run with no signal: %+v", o.pending)
	}
	var _ = changedHook
	if o.service() == nil || (*observeDesk)(nil).service() != nil {
		t.Errorf("service")
	}
}
