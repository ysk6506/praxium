package httpapi_test

import (
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The events of the objects that changed (REQ-1293, REQ-1294, ADR-0227) are cut for a caller by the judgement every read of an object makes. Every name here
// starts with eob.

type eobWorld struct {
	*kgWorld
	log          *events.Log
	alpha, beta  []string
	sites        []string
	grants       *grStore
	grantedSince time.Time
}

func eobNew(t *testing.T, scope *access.Scope) *eobWorld {
	t.Helper()
	at := time.Date(2030, 1, 2, 2, 0, 0, 0, time.UTC)
	store := &grStore{clock: kernel.NewManualClock(at.Add(time.Hour))}
	if scope != nil {
		store.grants = append(store.grants, access.Grant{ID: "g-1", SubjectID: "test-user", SubjectKind: access.SubjectPerson, Role: access.RoleViewer, MaxGrade: access.GradeOpen,
			Scope: *scope, GrantedBy: "root", GrantedAt: at})
	}
	log, err := events.NewLog(events.Config{Clock: kernel.NewManualClock(at.Add(time.Hour)), Bytes: kernel.NewSeededBytes(4)})
	if err != nil {
		t.Fatal(err)
	}
	w := &eobWorld{log: log, grants: store}
	w.kgWorld = buildKGWorld(t, kgOptions{grants: store, scopeKeys: true, rackLabels: true, events: log}, access.RoleViewer)
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	rack, _ := fx.Reg.ObjectTypeByName("Rack")
	site, _ := fx.Reg.ObjectTypeByName("Site")
	n := 0
	for _, o := range w.batch.Objects {
		id, err := graph.NewObjectID(o.Type, o.Key)
		if err != nil {
			t.Fatal(err)
		}
		switch o.Type {
		case rack.ID:
			if n%2 == 0 {
				w.alpha = append(w.alpha, id.String())
			} else {
				w.beta = append(w.beta, id.String())
			}
			n++
		case site.ID:
			w.sites = append(w.sites, id.String())
		}
	}
	if len(w.alpha) == 0 || len(w.beta) == 0 || len(w.sites) == 0 {
		t.Fatalf("the world has %d alpha racks, %d beta racks and %d sites", len(w.alpha), len(w.beta), len(w.sites))
	}
	return w
}

// changed appends the event of objects of a type that changed.
func (w *eobWorld) changed(typ, change string, ids []string, truncated bool) events.Event {
	w.t.Helper()
	ev, err := w.log.Append(events.KindObjectsChanged, events.Resource{Type: "kgs", ID: "main"}, "main", map[string]any{
		"type": typ, "change": change, "object_ids": ids, "truncated": truncated, "generation": 1})
	if err != nil {
		w.t.Fatal(err)
	}
	return ev
}

// seen is the object ids the caller is told of by the events its query picks, one list for each event.
func (w *eobWorld) seen(query string) [][]string {
	w.t.Helper()
	r := w.get("/v1/events?kinds=objects_changed" + query)
	if r.status != 200 {
		w.t.Fatalf("%s: %d %s", query, r.status, r.body)
	}
	var out [][]string
	for _, x := range r.json(w.t)["data"].([]any) {
		d := x.(map[string]any)["data"].(map[string]any)
		ids := []string{}
		for _, id := range d["object_ids"].([]any) {
			ids = append(ids, id.(string))
		}
		out = append(out, ids)
	}
	return out
}

func eobSame(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

// [REQ-1293]
// A caller that reads the whole KG is told the event as it is; a caller of one label of the racks is told the racks of that label only, and an event whose
// objects it may not read is not sent to it at all; a caller of the sites only is told none of the racks.
func TestEobTheObjectsOfAnEventAreThoseTheCallerMayRead(t *testing.T) {
	all := func(w *eobWorld) []string { return append(append([]string{}, w.alpha...), w.beta...) }
	w := eobNew(t, nil)
	w.changed("Rack", events.ChangeVolatile, all(w), false)
	if got := w.seen(""); len(got) != 1 || len(got[0]) != len(w.alpha)+len(w.beta) {
		t.Fatalf("a caller of the whole KG is told %v", got)
	}
	w = eobNew(t, &access.Scope{Conditions: map[string][]string{"domain_scope_label": {"alpha"}}})
	w.changed("Rack", events.ChangeVolatile, all(w), false)
	if got := w.seen(""); len(got) != 1 || !eobSame(got[0], w.alpha) {
		t.Fatalf("a caller of the label alpha is told %v, want %v", got, w.alpha)
	}
	w.changed("Rack", events.ChangeVolatile, w.beta, false)
	if got := w.seen(""); len(got) != 1 {
		t.Fatalf("an event of objects the caller may not read was sent: %v", got)
	}
	w.changed("Rack", events.ChangeVersioned, w.beta, true)
	if got := w.seen(""); len(got) != 1 {
		t.Fatalf("a truncated event of objects the caller may not read was sent: %v", got)
	}
	w = eobNew(t, &access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Site"}}})
	w.changed("Rack", events.ChangeVolatile, all(w), false)
	w.changed("Site", events.ChangeVersioned, w.sites, false)
	got := w.seen("")
	if len(got) != 1 || !eobSame(got[0], w.sites) {
		t.Fatalf("a caller of the sites is told %v, want the sites only", got)
	}
}

// [REQ-1294]
// The query of the events takes the type and the objects: an event of another type is left out, and of an event that is kept only the ids asked for stay.
func TestEobTheEventsAreFilteredByTheTypeAndTheObjects(t *testing.T) {
	w := eobNew(t, nil)
	w.changed("Rack", events.ChangeVolatile, append(append([]string{}, w.alpha...), w.beta...), false)
	w.changed("Site", events.ChangeVersioned, w.sites, false)
	if got := w.seen("&type=Site"); len(got) != 1 || !eobSame(got[0], w.sites) {
		t.Errorf("type=Site: %v", got)
	}
	if got := w.seen("&type=Rack,Site"); len(got) != 2 {
		t.Errorf("two types: %v", got)
	}
	if got := w.seen("&object_id=" + w.beta[0]); len(got) != 1 || !eobSame(got[0], []string{w.beta[0]}) {
		t.Errorf("one object: %v", got)
	}
	if got := w.seen("&type=Site&object_id=" + w.beta[0]); len(got) != 0 {
		t.Errorf("an object of another type: %v", got)
	}
	for _, bad := range []string{"&type=not%20a%20type", "&object_id=a%20b"} {
		if r := w.get("/v1/events?kinds=objects_changed" + bad); r.status != 400 && r.status != 422 {
			t.Errorf("%s: %d %s", bad, r.status, r.body)
		}
	}
	// an event that says truncated is kept for the caller of the type though no id is left of the ones asked for: it says to read the type again
	w.changed("Rack", events.ChangeVersioned, w.alpha[:1], true)
	if got := w.seen("&type=Rack&object_id=" + w.beta[0]); len(got) != 2 || len(got[1]) != 0 {
		t.Errorf("a truncated event: %v", got)
	}
}
