package kgsql

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The built-in reads of a caller whose rows are cut by object conditions (ADR-0204) read the scoped set of the query schema; the engine of the snapshots reads the
// same conditions from the read filter. Both are made of the same grants, so for every question they must give the objects the conditions allow and no other.

// markName makes the property name of the Common trait a scope key: every object has one, so conditions on its values pick objects of every type.
func markName(d *model.Definitions) {
	for i := range d.Traits {
		for j := range d.Traits[i].Properties {
			p := &d.Traits[i].Properties[j]
			p.ScopeKey = p.Name == "name" && d.Traits[i].Name == "Common"
		}
	}
}

// [REQ-165] The built-in reads of the reader on the executor give a caller with conditions what the engine of the snapshots gives it: the objects the conditions allow, the
// links between two of them, and no object, count, neighbour or step of a walk that the conditions do not allow.
func TestTheBuiltInReadsOfAScopedCallerAreThoseOfTheSnapshotsAndHoldNoHiddenObject(t *testing.T) {
	pgconn.TestInParallel(t) // its own database; the tests that time a wait stay alone (ADR-0247)
	r := newRigWith(t, 9, 500, markName)
	ctx := context.Background()
	common := query.Common{KG: graph.MainAlias}
	all, err := r.old.Find(ctx, query.FindInput{Common: common}, query.AllowAll())
	if err != nil {
		t.Fatal(err)
	}
	// the names of the objects of the first types: a part of the world, with links that leave it
	var names []string
	seen := map[string]bool{}
	byID := map[string]string{}
	for _, c := range all.Data.CountsByType {
		in := query.FindInput{Common: common, ObjectType: c.ObjectType}
		in.Limit, in.Shape = query.MaxLimit, query.ShapeItems
		a, err := r.old.Find(ctx, in, query.AllowAll())
		if err != nil {
			t.Fatal(err)
		}
		for i, it := range a.Data.Items {
			byID[it.ObjectID] = it.DisplayName
			if i%3 == 0 && !seen[it.DisplayName] && len(names) < 200 {
				seen[it.DisplayName] = true
				names = append(names, it.DisplayName)
			}
		}
	}
	if len(names) < 20 {
		t.Fatalf("the world has too few names: %d", len(names))
	}
	sort.Strings(names)
	cond := map[string][]string{"name": names}
	filter := query.NewGrants(r.reg, false, query.Grant{Max: model.SensitivityConfidential, Conditions: cond})
	who := kgread.Who{Account: "tester", Grade: model.SensitivityConfidential,
		Scope: model.NewRowScope(r.reg, []model.ScopeRule{{Conditions: cond}})}

	allowed := map[string]bool{}
	for id, name := range byID {
		if seen[name] {
			allowed[id] = true
		}
	}
	if len(allowed) == 0 || len(allowed) >= len(byID) {
		t.Fatalf("the conditions allow %d of %d objects", len(allowed), len(byID))
	}
	compared := 0
	same := func(what string, old, got func() (string, error)) {
		t.Helper()
		if r.same(what, old, got) {
			compared++
		}
	}
	// the counts and the items of find
	findIn := query.FindInput{Common: common}
	same("find all", func() (string, error) {
		a, err := r.old.Find(ctx, findIn, filter)
		return show(t, a.Data) + show(t, a.Meta.ResultComplete.Total), err
	}, func() (string, error) {
		a, err := r.rd.Find(ctx, who, findIn)
		return show(t, a.Data) + show(t, a.Meta.ResultComplete.Total), err
	})
	got := 0
	for _, c := range all.Data.CountsByType[:min(6, len(all.Data.CountsByType))] {
		in := query.FindInput{Common: common, ObjectType: c.ObjectType}
		in.Limit, in.Shape = query.MaxLimit, query.ShapeItems
		a, err := r.rd.Find(ctx, who, in)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range a.Data.Items {
			got++
			if !allowed[it.ObjectID] {
				t.Errorf("find %s gave %s (%s), which the conditions do not allow", c.ObjectType, it.ObjectID, it.DisplayName)
			}
		}
		same("find "+c.ObjectType, func() (string, error) {
			a, err := r.old.Find(ctx, in, filter)
			return show(t, a.Data) + show(t, a.Meta.ResultComplete.Total), err
		}, func() (string, error) {
			a, err := r.rd.Find(ctx, who, in)
			return show(t, a.Data) + show(t, a.Meta.ResultComplete.Total), err
		})
	}
	if got == 0 {
		t.Fatal("the scoped reader found nothing")
	}
	// get: an object the conditions allow is read, one they do not allow is as if it were not there, by id
	var inside, outside string
	for id := range byID {
		if allowed[id] && (inside == "" || id < inside) {
			inside = id
		}
		if !allowed[id] && (outside == "" || id < outside) {
			outside = id
		}
	}
	for _, id := range []string{inside, outside} {
		get := query.GetInput{Common: common, ObjectID: id, Include: []string{query.IncludeAttributes, query.IncludeLinkCounts, query.IncludeIdentifiers}}
		same("get "+id, func() (string, error) { a, err := r.old.Get(ctx, get, filter); return gotten(t, a.Data), err },
			func() (string, error) { a, err := r.rd.Get(ctx, who, get); return gotten(t, a.Data), err })
	}
	if a, err := r.rd.Get(ctx, who, query.GetInput{Common: common, ObjectID: outside}); err == nil && strings.Contains(show(t, a.Data), byID[outside]) {
		t.Errorf("get of an object the conditions do not allow gave it: %s", show(t, a.Data))
	}
	// the neighbours and the reachable set of every object inside that has some: no peer, via object or object reached is outside
	checked := 0
	for id := range allowed {
		if checked >= 25 {
			break
		}
		in := query.NeighborsInput{Common: common, ObjectID: id, Direction: "both", MaxSteps: 2}
		in.Limit, in.Shape = query.MaxLimit, query.ShapeItems
		a, err := r.rd.Neighbors(ctx, who, in)
		if err != nil {
			t.Fatalf("neighbors of %s: %v", id, err)
		}
		if len(a.Data.Items) == 0 {
			continue
		}
		checked++
		for _, it := range a.Data.Items {
			if !allowed[it.PeerObjectID] || it.ViaObjectID != nil && !allowed[*it.ViaObjectID] {
				t.Errorf("the neighbours of %s hold %s via %v, which the conditions do not allow", id, it.PeerObjectID, it.ViaObjectID)
			}
		}
		// one step: the links at the object to objects the conditions allow, as the snapshots give them
		one := in
		one.MaxSteps = 1
		same("neighbors of "+id, func() (string, error) {
			a, err := r.old.Neighbors(ctx, one, filter)
			return walked(t, a.Data, 1), err
		}, func() (string, error) {
			a, err := r.rd.Neighbors(ctx, who, one)
			return walked(t, a.Data, 1), err
		})
		// more steps: a walk of a caller whose rows are cut does not go on through an object it may not read (the snapshots go on through it and say via_hidden), so
		// its items are among the items of the snapshots and none of them is by a hidden object
		oldWalk, err := r.old.Neighbors(ctx, in, filter)
		if err != nil {
			t.Fatal(err)
		}
		inOld := map[string]bool{}
		for _, it := range oldWalk.Data.Items {
			inOld[it.LinkID] = true
		}
		for _, it := range a.Data.Items {
			if !inOld[it.LinkID] || it.ViaHidden {
				t.Errorf("the walk of %s holds link %s to %s, which the snapshots do not give (or says via_hidden)", id, it.LinkID, it.PeerObjectID)
			}
		}
		lt := a.Data.Items[0].LinkType
		reach := query.ReachInput{Common: common, ObjectID: id, LinkTypes: []string{lt}, Direction: "both", MaxDepth: 3}
		b, err := r.rd.Reach(ctx, who, reach)
		if err != nil {
			t.Fatalf("reach of %s: %v", id, err)
		}
		walkIn := query.NeighborsInput{Common: common, ObjectID: id, Direction: "both", MaxSteps: 3, LinkTypes: []string{lt}}
		walkIn.Limit, walkIn.Shape = query.MaxLimit, query.ShapeItems
		w, err := r.old.Neighbors(ctx, walkIn, filter)
		if err != nil {
			t.Fatal(err)
		}
		inWalk := map[string]bool{}
		for _, it := range w.Data.Items {
			inWalk[it.PeerObjectID] = true
		}
		for _, it := range b.Data.Items {
			if !allowed[it.ObjectID] || !inWalk[it.ObjectID] {
				t.Errorf("the reachable set of %s holds %s, which the conditions or the snapshots do not allow", id, it.ObjectID)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no object inside had a neighbour")
	}
	// the same walk from an object outside: it is not there to start from
	if a, err := r.rd.Neighbors(ctx, who, query.NeighborsInput{Common: common, ObjectID: outside, Direction: "both", MaxSteps: 1}); err == nil && len(a.Data.Items) > 0 {
		t.Errorf("a walk from an object the conditions do not allow gave %d items", len(a.Data.Items))
	}
	if compared < 8 {
		t.Fatalf("only %d answers were compared", compared)
	}
}
