package savedquery

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// The saved queries and the edge definitions as items of the definition store (ADR-0195), on a store of definitions that lives in memory: the items by kind and
// name, a revision for each content, the refusals of a put over an item that is there or that has moved on.

// fakeNow is the time every item of the fake store was made at.
var fakeNow = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

type fakeDefs struct {
	mu    sync.Mutex
	items map[string]DefItem // kind/name
	puts  int
}

func newFakeDefs() *fakeDefs { return &fakeDefs{items: map[string]DefItem{}} }

func (f *fakeDefs) Items(_ context.Context, kind string) ([]DefItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []DefItem
	for k, it := range f.items {
		if strings.HasPrefix(k, kind+"/") {
			out = append(out, it)
		}
	}
	return out, nil
}

func (f *fakeDefs) Put(_ context.Context, changes []DefChange, actor, _ string) (map[string]DefItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]DefItem{}
	for _, c := range changes {
		key := c.Kind + "/" + c.Name
		old, had := f.items[key]
		switch {
		case c.Remove:
			delete(f.items, key)
			f.puts++
			continue
		case c.MustBeNew && had:
			return nil, ErrItemExists
		case c.IfRev != 0 && (!had || old.RevNo != c.IfRev):
			return nil, ErrItemStale
		}
		hash := fmt.Sprintf("h%x", len(c.Body)*31+int(c.Body[len(c.Body)/2]))
		if had && string(old.Body) == string(c.Body) {
			out[c.Name] = old
			continue
		}
		it := DefItem{ItemID: map[string]string{"saved_query": "sq.", "edge_definition": "ed."}[c.Kind] + c.Name, Name: c.Name, RevNo: old.RevNo + 1, ContentHash: hash + fmt.Sprint(old.RevNo+1),
			Body: c.Body, CreatedBy: actor, CreatedAt: fakeNow, UpdatedBy: actor, UpdatedAt: fakeNow}
		if had {
			it.CreatedBy, it.CreatedAt = old.CreatedBy, old.CreatedAt
		}
		f.items[key] = it
		out[c.Name] = it
		f.puts++
	}
	return out, nil
}

// put stores an item as another path would (a merged proposal), without the service.
func (f *fakeDefs) put(kind, name string, body any) {
	raw, _ := json.Marshal(body)
	if _, err := f.Put(context.Background(), []DefChange{{Kind: kind, Name: name, Body: raw}}, "merger", ""); err != nil {
		panic(err)
	}
}

func (w *world) withDefs() *fakeDefs {
	w.t.Helper()
	defs := newFakeDefs()
	svc, err := New(Config{Pool: w.pool, Runner: w.exec, Clock: kernel.SystemClock{}, Log: slogDiscard(), Defs: defs})
	if err != nil {
		w.t.Fatal(err)
	}
	w.svc = svc
	return defs
}

// [REQ-592] A saved query is an item of the definition store: saved over REST it is stored first, the revision of the record is the revision of the item,
// and a change of a revision that was not read, or of an id that is there, is refused.
func TestASavedQueryIsAnItemOfTheDefinitionStore(t *testing.T) {
	w := newWorld(t)
	defs := w.withDefs()
	rec := w.must(doc("by-serial", plainSQL, serialParam()))
	it, ok := defs.items["saved_query/by-serial"]
	if !ok || rec.ItemID != "sq.by-serial" || rec.Revision != 1 || rec.ContentHash != it.ContentHash || it.CreatedBy != "editor-1" {
		t.Fatalf("the item is stored with the query: %+v %+v", rec, it)
	}
	var stored Doc
	if err := json.Unmarshal(it.Body, &stored); err != nil || stored.SQL != plainSQL || stored.Limits.MaxRows == 0 {
		t.Fatalf("the body is the document, normalized: %v %+v", err, stored)
	}
	if _, err := w.create(doc("by-serial", plainSQL, serialParam())); kernel.CodeOf(err) != kernel.CodeConflict {
		t.Fatalf("an id that is there is a conflict: %v", err)
	}
	next := doc("by-serial", `SELECT serial FROM machine WHERE serial = :serial`, serialParam())
	rec2, err := w.svc.Replace(context.Background(), "by-serial", SaveInput{Doc: next, Actor: "editor-2", IfRevision: rec.Revision})
	if err != nil || rec2.Revision != 2 || rec2.CreatedBy != "editor-1" {
		t.Fatalf("a new revision of the item: %v %+v", err, rec2)
	}
	if _, err := w.svc.Replace(context.Background(), "by-serial", SaveInput{Doc: next, Actor: "editor-2", IfRevision: 1}); err == nil {
		t.Fatalf("revision 1 was not the one that was read")
	}
	if err := w.svc.Delete(context.Background(), "by-serial", "editor-2"); err != nil {
		t.Fatal(err)
	}
	if _, ok := defs.items["saved_query/by-serial"]; ok {
		t.Fatalf("the item goes with the query")
	}
	if _, err := w.svc.Get(context.Background(), "by-serial"); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("and the row: %v", err)
	}
}

// [REQ-592] What a proposal merges into the definition store reaches the table: a new item is prepared and kept, a changed one is prepared again, a removed
// one goes, and an item that the database cannot prepare is kept as broken with the reason.
func TestTheTableFollowsTheItemsOfTheMainLine(t *testing.T) {
	w := newWorld(t)
	defs := w.withDefs()
	ctx := context.Background()
	defs.put("saved_query", "by-serial", doc("by-serial", plainSQL, serialParam()).Normalize())
	if err := w.svc.Sync(ctx, "system"); err != nil {
		t.Fatal(err)
	}
	rec, err := w.svc.Get(ctx, "by-serial")
	if err != nil || rec.Status != StatusOK || rec.MinGrade != "open" || rec.Revision != 1 || rec.ItemID != "sq.by-serial" || rec.CreatedBy != "merger" {
		t.Fatalf("a new item is a prepared row: %v %+v", err, rec)
	}
	if res, err := w.call("by-serial", model.SensitivityOpen, map[string]any{"serial": "SN-B"}); err != nil || len(res.Rows) != 1 {
		t.Fatalf("and it is called: %v %v", res, err)
	}
	defs.put("saved_query", "by-serial", doc("by-serial", cpusSQL[:0]+`SELECT serial, cpus FROM machine WHERE serial = :serial`, serialParam()).Normalize())
	defs.put("saved_query", "wrong", doc("wrong", `SELECT nothing FROM machine`).Normalize())
	if err := w.svc.Sync(ctx, "system"); err != nil {
		t.Fatal(err)
	}
	rec, _ = w.svc.Get(ctx, "by-serial")
	if rec.Revision != 2 || rec.MinGrade != "restricted" {
		t.Fatalf("a changed item is prepared again (cpus is restricted): %+v", rec)
	}
	if bad, err := w.svc.Get(ctx, "wrong"); err != nil || bad.Status != StatusBroken || len(bad.Problems) == 0 {
		t.Fatalf("an item the database cannot prepare is a broken row: %v %+v", err, bad)
	}
	delete(defs.items, "saved_query/wrong")
	if err := w.svc.Sync(ctx, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Get(ctx, "wrong"); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("an item that is gone is a row that is gone: %v", err)
	}
}

// [REQ-592] A row that was written before the kind existed is moved into the definition store, once, with its document and the revision of the item.
func TestRowsOfTheTableAreMovedIntoTheDefinitionStore(t *testing.T) {
	w := newWorld(t)
	old := w.must(doc("old-one", plainSQL, serialParam()))
	if _, err := w.svc.Replace(context.Background(), "old-one", SaveInput{Doc: doc("old-one", plainSQL, serialParam()), Actor: "editor-1", IfRevision: old.Revision}); err != nil {
		t.Fatal(err)
	}
	defs := w.withDefs()
	ctx := context.Background()
	if err := w.svc.Sync(ctx, "system"); err != nil {
		t.Fatal(err)
	}
	it, ok := defs.items["saved_query/old-one"]
	rec, err := w.svc.Get(ctx, "old-one")
	if !ok || err != nil || rec.ItemID != it.ItemID || rec.ContentHash != it.ContentHash || rec.Revision != it.RevNo || rec.Status != StatusOK || rec.MinGrade != "open" {
		t.Fatalf("the row is the record of the item: %v %+v %+v", err, rec, it)
	}
	before := defs.puts
	if err := w.svc.Sync(ctx, "system"); err != nil || defs.puts != before {
		t.Fatalf("a second time moves nothing: %v %d %d", err, before, defs.puts)
	}
}

const chainEdge = `SELECT a.id AS src, b.id AS dst FROM machine a JOIN machine b ON b.id = a.id + 1`

func edgeDoc(id, sql string) EdgeDoc {
	return EdgeDoc{ID: id, Title: "Title of " + id, Description: "What an edge of " + id + " means.", SQL: sql}
}

// [REQ-600] An edge definition that is stored becomes a view of the query schemas of every KG, the graph functions take its name, and the grade a caller reads it
// from is the first the SELECT works at.
func TestAnEdgeDefinitionBecomesAViewTheGraphFunctionsTake(t *testing.T) {
	w := newWorld(t)
	defs := w.withDefs()
	ctx := context.Background()
	defs.put("edge_definition", "next-machine", edgeDoc("next-machine", chainEdge))
	if err := w.svc.ReconcileEdges(ctx); err != nil {
		t.Fatal(err)
	}
	e, err := w.svc.Edge(ctx, "next-machine")
	if err != nil || e.View != "next_machine" || len(e.KGs) != 1 || e.KGs[0].State != EdgeOK || e.KGs[0].MinGrade != "open" {
		t.Fatalf("usable in the one KG from the open grade: %v %+v", err, e)
	}
	res, err := w.ask(model.SensitivityOpen, `SELECT id, depth FROM reachable(start => 1, edges => ARRAY['next_machine'])`)
	if err != nil || len(res.Rows) != 2 {
		t.Fatalf("1 reaches 2 and 3 by the view: %v %v", res, err)
	}
	// a second reconcile finds everything in place and touches nothing
	stamp := e.KGs[0].CheckedAt
	if err := w.svc.ReconcileEdges(ctx); err != nil {
		t.Fatal(err)
	}
	if e2, _ := w.svc.Edge(ctx, "next-machine"); !e2.KGs[0].CheckedAt.Equal(stamp) {
		t.Fatalf("a KG that is as the definition says is not touched")
	}
	// the definition changes: the view is made again
	defs.put("edge_definition", "next-machine", edgeDoc("next-machine", `SELECT a.id AS src, b.id AS dst FROM machine a JOIN machine b ON b.id = a.id + 2`))
	if err := w.svc.ReconcileEdges(ctx); err != nil {
		t.Fatal(err)
	}
	if res, err = w.ask(model.SensitivityOpen, `SELECT id, depth FROM reachable(start => 1, edges => ARRAY['next_machine'])`); err != nil || len(res.Rows) != 1 {
		t.Fatalf("1 reaches 3 only now: %v %v", res, err)
	}
	// the definition goes: the view goes
	delete(defs.items, "edge_definition/next-machine")
	if err := w.svc.ReconcileEdges(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := w.ask(model.SensitivityOpen, `SELECT id, depth FROM reachable(start => 1, edges => ARRAY['next_machine'])`); err == nil {
		t.Fatalf("no such edge any more")
	}
}

// [REQ-600] Where the view cannot be made the definition is unusable in that KG with the reason, and one that works at a higher grade only says from which.
func TestAnEdgeDefinitionThatCannotBeMadeIsUnusableInThatKGWithTheReason(t *testing.T) {
	w := newWorld(t)
	defs := w.withDefs()
	ctx := context.Background()
	defs.put("edge_definition", "no-such-column", edgeDoc("no-such-column", `SELECT a.id AS src, a.rack AS dst FROM machine a`))
	defs.put("edge_definition", "wrong-shape", edgeDoc("wrong-shape", `SELECT a.id AS src, a.name AS dst FROM machine a`))
	defs.put("edge_definition", "by-cpus", edgeDoc("by-cpus", `SELECT a.id AS src, b.id AS dst FROM machine a JOIN machine b ON b.id <> a.id WHERE a.cpus > 0`))
	defs.put("edge_definition", "writes", edgeDoc("writes", `SELECT 1::bigint AS src, pg_sleep(1)::text::bigint AS dst`))
	if err := w.svc.ReconcileEdges(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"no-such-column": "does not exist", "wrong-shape": "bigint", "writes": "refused"} {
		e, err := w.svc.Edge(ctx, id)
		if err != nil || e.KGs[0].State != EdgeUnusable || !strings.Contains(e.KGs[0].Reason, want) {
			t.Errorf("%s is unusable in the KG, saying %q: %v %+v", id, want, err, e.KGs)
		}
	}
	if e, _ := w.svc.Edge(ctx, "by-cpus"); e.KGs[0].State != EdgeOK || e.KGs[0].MinGrade != "restricted" {
		t.Errorf("cpus is restricted, so the view works from that grade: %+v", e.KGs)
	}
	if _, err := w.ask(model.SensitivityOpen, `SELECT id, depth FROM reachable(start => 1, edges => ARRAY['by_cpus'])`); err == nil {
		t.Errorf("a caller of the open grade does not see it")
	}
	if res, err := w.ask(model.SensitivityRestricted, `SELECT id, depth FROM reachable(start => 1, edges => ARRAY['by_cpus'])`); err != nil || len(res.Rows) != 2 {
		t.Errorf("a caller of the restricted grade does: %v %v", res, err)
	}
	// an edge definition never takes the place of a view of the model
	defs.put("edge_definition", "machine", edgeDoc("machine", chainEdge))
	if err := w.svc.ReconcileEdges(ctx); err != nil {
		t.Fatal(err)
	}
	if e, _ := w.svc.Edge(ctx, "machine"); e.KGs[0].State != EdgeUnusable || !strings.Contains(e.KGs[0].Reason, "another object") {
		t.Errorf("the name of the type view: %+v", e.KGs)
	}
	if res, err := w.ask(model.SensitivityOpen, `SELECT serial FROM machine ORDER BY serial`); err != nil || len(res.Rows) != 3 {
		t.Errorf("the type view stands: %v %v", res, err)
	}
}

// [REQ-600] The definition of an edge is judged without a database: its name makes a name of a view, and its text is screened as any query is.
func TestAnEdgeDefinitionIsValidatedWithoutADatabase(t *testing.T) {
	if ps := edgeDoc("ok-edge", chainEdge).Validate(); len(ps) != 0 {
		t.Fatalf("a good one: %+v", ps)
	}
	bad := EdgeDoc{ID: "Bad Id", SQL: `DELETE FROM machine`}.Validate()
	var codes []string
	for _, p := range bad {
		codes = append(codes, p.Code+"@"+p.Pointer)
	}
	for _, want := range []string{CodeEdgeName + "@/id", CodeRequired + "@/title", CodeRequired + "@/description", CodeEdgeSQL + "@/sql"} {
		if !strings.Contains(strings.Join(codes, " "), want) {
			t.Errorf("%s is not told: %v", want, codes)
		}
	}
}

// [REQ-624] The settings of the plan that a saved query carries are numbers inside the bounds, and the executor runs the query with them.
func TestAQueryCarriesTheSettingsOfItsPlanInsideTheBounds(t *testing.T) {
	w := newWorld(t)
	d := doc("memory", `SELECT current_setting('work_mem') AS work_mem, current_setting('max_parallel_workers_per_gather') AS workers`)
	if res, err := w.run2(w.must(d), nil); err != nil || res.Rows[0][0] != "16MB" || res.Rows[0][1] != "0" {
		t.Fatalf("the executor's own settings hold: %v %v", res, err)
	}
	d.ID, d.Plan = "memory-more", &PlanSettings{WorkMemMB: 48, ParallelWorkers: 2}
	if res, err := w.run2(w.must(d), nil); err != nil || res.Rows[0][0] != "48MB" || res.Rows[0][1] != "2" {
		t.Fatalf("the query asks for more: %v %v", res, err)
	}
	d.ID, d.Plan = "memory-over", &PlanSettings{WorkMemMB: 4096, ParallelWorkers: 9}
	if _, err := w.create(d); !strings.Contains(problemCodes(err), "saved_query.limits.over_executor@/plan/work_mem_mb") ||
		!strings.Contains(problemCodes(err), "saved_query.limits.over_executor@/plan/parallel_workers") {
		t.Fatalf("over the bounds of the executor: %s", problemCodes(err))
	}
}

func (w *world) run2(rec Record, params map[string]any) (*queryexec.Result, error) {
	return w.call(rec.Doc.ID, model.SensitivityOpen, params)
}

// ask runs a free-form query as a person on the one KG.
func (w *world) ask(grade model.Sensitivity, q string) (*queryexec.Result, error) {
	return w.svc.RunAdHoc(context.Background(), AdHoc{Caller: queryexec.Caller{Account: "alice", Human: true, AdHoc: true}, Grade: grade, SQL: q})
}
