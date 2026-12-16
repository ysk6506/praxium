package kgsql

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// around shows the text at the first place two texts differ.
func around(a, b string) string {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	from := max(0, n-200)
	out := fmt.Sprintf("first difference at %d\nold ...%s\nnew ...%s", n, a[from:min(len(a), n+300)], b[from:min(len(b), n+300)])
	// the lines that only one of them has
	la, lb := strings.Split(a, "\n"), strings.Split(b, "\n")
	inA, inB := map[string]bool{}, map[string]bool{}
	for _, l := range la {
		inA[l] = true
	}
	for _, l := range lb {
		inB[l] = true
	}
	shown := 0
	for _, l := range la {
		if !inB[l] && shown < 6 {
			out += "\nonly old: " + l
			shown++
		}
	}
	for _, l := range lb {
		if !inA[l] && shown < 12 {
			out += "\nonly new: " + l
			shown++
		}
	}
	return out
}

func why(err error) string {
	var qr *kgread.QueryRefused
	if errors.As(err, &qr) {
		return fmt.Sprintf("%v [%s %s]", err, qr.SQLState, qr.Value)
	}
	return fmt.Sprint(err)
}

// same compares what the engine of the snapshots and the reader on the executor answer to one question, in the part of the answer both promise.
func (r *rig) same(what string, old, got func() (string, error)) bool {
	r.t.Helper()
	a, errA := old()
	b, errB := got()
	if (errA == nil) != (errB == nil) || (errA != nil && kernel.CodeOf(errA) != kernel.CodeOf(errB)) {
		r.t.Errorf("%s: the engine of the snapshots says %v, the reader says %s", what, errA, why(errB))
		return false
	}
	if a != b {
		r.t.Errorf("%s differs: %s", what, around(a, b))
		return false
	}
	return true
}

// [REQ-589] [REQ-590] [REQ-140] [REQ-230] [REQ-250] [REQ-251] [REQ-254] The built-in reads over the query executor give the answers the engine of the snapshots
// gave, over a generated world, at the head and at older change numbers: what find, get and neighbors hold, and which links a walk goes along. (The parity
// test of ADR-0198: the engine of the snapshots is deleted once this passes.)
func TestTheBuiltInReadsOnTheExecutorGiveTheAnswersOfTheEngineOfTheSnapshots(t *testing.T) {
	pgconn.TestInParallel(t) // its own database; the tests that time a wait stay alone (ADR-0247)
	r := newRig(t, 9, 500)
	ctx := context.Background()
	if r.head < 3 {
		t.Fatalf("the load is too small to have a past: head %d", r.head)
	}
	points := []*int64{nil}
	for _, seq := range []int64{1, r.head / 2, r.head - 1} {
		seq := seq
		points = append(points, &seq)
	}
	compared := 0
	for _, seq := range points {
		label := "head"
		if seq != nil {
			label = fmt.Sprintf("seq %d", *seq)
		}
		common := query.Common{KG: graph.MainAlias, ChangeSeq: seq}
		first, err := r.old.Find(ctx, query.FindInput{Common: common}, query.AllowAll())
		if err != nil {
			t.Fatal(err)
		}
		if len(first.Data.CountsByType) < 3 {
			t.Fatalf("the world has %d types at %s", len(first.Data.CountsByType), label)
		}
		findBoth := func(what string, in query.FindInput) {
			t.Helper()
			ok := r.same(what+" at "+label,
				func() (string, error) {
					a, err := r.old.Find(ctx, in, query.AllowAll())
					return show(t, a.Data) + show(t, a.Meta.ResultComplete.Total), err
				},
				func() (string, error) {
					a, err := r.rd.Find(ctx, everything, in)
					return show(t, a.Data) + show(t, a.Meta.ResultComplete.Total), err
				})
			if ok {
				compared++
			}
		}
		findBoth("find all", query.FindInput{Common: common})
		var someone query.FindItem
		for _, c := range first.Data.CountsByType[:3] {
			in := query.FindInput{Common: common, ObjectType: c.ObjectType}
			in.Limit, in.Shape = 15, query.ShapeItems
			findBoth("find "+c.ObjectType, in)
			ans, err := r.old.Find(ctx, in, query.AllowAll())
			if err != nil {
				t.Fatal(err)
			}
			if len(ans.Data.Items) > 0 && someone.ObjectID == "" {
				someone = ans.Data.Items[0]
			}
		}
		if someone.ObjectID == "" {
			t.Fatalf("no object at %s", label)
		}
		inc := []string{query.IncludeAttributes, query.IncludeIdentifiers, query.IncludeLinkCounts, query.IncludeEvidence, query.IncludeProvenance}
		get := query.GetInput{Common: common, ObjectID: someone.ObjectID, Include: inc}
		if r.same("get at "+label,
			func() (string, error) { a, err := r.old.Get(ctx, get, query.AllowAll()); return gotten(t, a.Data), err },
			func() (string, error) { a, err := r.rd.Get(ctx, everything, get); return gotten(t, a.Data), err }) {
			compared++
		}
		// filters made from what the object holds
		a, err := r.old.Get(ctx, get, query.AllowAll())
		if err != nil {
			t.Fatal(err)
		}
		for _, at := range a.Data.Attributes {
			s, isText := at.Value.(string)
			if at.Masked || at.Volatile || at.Deprecated || !isText || len(s) < 3 {
				continue
			}
			base := query.FindInput{Common: common, ObjectType: someone.ObjectType}
			base.Shape = query.ShapeItems
			eq, pre, in, rng := base, base, base, base
			eq.Attributes = []query.AttrFilter{{Name: at.Name, Op: query.OpEquals, Values: []string{s}}}
			pre.Attributes = []query.AttrFilter{{Name: at.Name, Op: query.OpPrefix, Values: []string{s[:2]}}}
			in.Attributes = []query.AttrFilter{{Name: at.Name, Op: query.OpIn, Values: []string{s, "no such value"}}}
			rng.Attributes = []query.AttrFilter{{Name: at.Name, Op: query.OpRange, Values: []string{s, ""}}}
			findBoth("find "+at.Name+" equals", eq)
			findBoth("find "+at.Name+" prefix", pre)
			findBoth("find "+at.Name+" in", in)
			findBoth("find "+at.Name+" range", rng)
			break
		}
		txt := query.FindInput{Common: common, Text: strings.ToLower(someone.DisplayName[:min(4, len(someone.DisplayName))])}
		txt.Shape = query.ShapeItems
		findBoth("find text", txt)
		if len(a.Data.Identifiers) > 0 {
			id := a.Data.Identifiers[0]
			byIdent := query.FindInput{Common: common, Identifier: &query.IdentifierFilter{Scheme: id.Scheme, Value: id.Value}}
			byIdent.Shape = query.ShapeItems
			findBoth("find identifier", byIdent)
			byID := query.GetInput{Common: common, Identifier: &query.IdentifierFilter{Scheme: id.Scheme, Value: id.Value}, Include: []string{query.IncludeAttributes}}
			if r.same("get by identifier at "+label,
				func() (string, error) {
					a, err := r.old.Get(ctx, byID, query.AllowAll())
					return show(t, a.Data.Object), err
				},
				func() (string, error) { a, err := r.rd.Get(ctx, everything, byID); return show(t, a.Data.Object), err }) {
				compared++
			}
		}
		for _, dir := range []string{"out", "in", "both"} {
			for steps := 1; steps <= 3; steps++ {
				in := query.NeighborsInput{Common: common, ObjectID: someone.ObjectID, Direction: dir, MaxSteps: steps}
				in.Limit, in.Shape = query.MaxLimit, query.ShapeItems
				if r.same(fmt.Sprintf("neighbors %s %d at %s", dir, steps, label),
					func() (string, error) {
						a, err := r.old.Neighbors(ctx, in, query.AllowAll())
						return walked(t, a.Data, steps), err
					},
					func() (string, error) {
						a, err := r.rd.Neighbors(ctx, everything, in)
						return walked(t, a.Data, steps), err
					}) {
					compared++
				}
			}
		}
		if g, err := r.old.Neighbors(ctx, query.NeighborsInput{Common: common, ObjectID: someone.ObjectID, Direction: "both", MaxSteps: 1}, query.AllowAll()); err == nil && len(g.Data.Groups) > 0 {
			grp := g.Data.Groups[0]
			in := query.NeighborsInput{Common: common, ObjectID: someone.ObjectID, Direction: "both", MaxSteps: 2, LinkTypes: []string{grp.LinkType}, PeerTypes: []string{grp.PeerType}}
			in.Limit, in.Shape = query.MaxLimit, query.ShapeItems
			if r.same("neighbors filtered at "+label,
				func() (string, error) {
					a, err := r.old.Neighbors(ctx, in, query.AllowAll())
					return walked(t, a.Data, 2), err
				},
				func() (string, error) {
					a, err := r.rd.Neighbors(ctx, everything, in)
					return walked(t, a.Data, 2), err
				}) {
				compared++
			}
			// the reachable set is the objects of the walk, once each, with the nearest step they were found at
			reach := query.ReachInput{Common: common, ObjectID: someone.ObjectID, LinkTypes: []string{grp.LinkType}, Direction: "both", MaxDepth: 2}
			walkIn := query.NeighborsInput{Common: common, ObjectID: someone.ObjectID, Direction: "both", MaxSteps: 2, LinkTypes: []string{grp.LinkType}}
			walkIn.Limit, walkIn.Shape = query.MaxLimit, query.ShapeItems
			if r.same("reach at "+label,
				func() (string, error) {
					a, err := r.old.Neighbors(ctx, walkIn, query.AllowAll())
					return reached(a.Data, someone.ObjectID), err
				},
				func() (string, error) {
					a, err := r.rd.Reach(ctx, everything, reach)
					var out []string
					for _, it := range a.Data.Items {
						out = append(out, fmt.Sprintf("%s@%d", it.ObjectID, it.Depth))
					}
					sort.Strings(out)
					return strings.Join(out, " "), err
				}) {
				compared++
			}
		}
	}
	if compared < 60 {
		t.Fatalf("only %d answers were compared", compared)
	}
}

// walked is the body of a neighbors answer without what the two engines say differently by design: the order of the items (the reader orders by the type of
// the link and the two ends, the snapshots by the id of the link), and the side a link is told from when both its ends were reached before its step (told once, from
// the end the walk got to first: the snapshots took the end of the first link, by the id of the link, the reader takes the end with the smaller object number). Such a
// link is written as the link and the two ends, and the groups of a walk of more than one step as their sum.
func walked(t *testing.T, d query.NeighborsData, steps int) string {
	before := func(step int) map[string]bool {
		out := map[string]bool{d.Object.ObjectID: true}
		for _, it := range d.Items {
			if it.Step < step {
				out[it.PeerObjectID] = true
			}
		}
		return out
	}
	var items []string
	for _, it := range d.Items {
		if it.Step >= 2 && before(it.Step)[it.PeerObjectID] && it.ViaObjectID != nil {
			ends := []string{*it.ViaObjectID, it.PeerObjectID}
			sort.Strings(ends)
			items = append(items, fmt.Sprintf("between %s %s step %d link %s %s %s %s %s", ends[0], ends[1], it.Step, it.LinkID, it.LinkType, it.Meaning, it.Grade, it.Basis))
			continue
		}
		items = append(items, show(t, it))
	}
	sort.Strings(items)
	groups := show(t, d.Groups)
	if steps > 1 {
		n := 0
		for _, g := range d.Groups {
			n += g.Count
		}
		groups = fmt.Sprint("groups ", len(d.Groups) > 0, " ", n)
	}
	return show(t, d.Object) + groups + "\n" + strings.Join(items, "\n")
}

// reached is the objects of a walk, with the least step each was found at.
func reached(d query.NeighborsData, start string) string {
	best := map[string]int{}
	for _, it := range d.Items {
		if it.PeerObjectID == start {
			continue
		}
		if s, ok := best[it.PeerObjectID]; !ok || it.Step < s {
			best[it.PeerObjectID] = it.Step
		}
	}
	var out []string
	for id, s := range best {
		out = append(out, fmt.Sprintf("%s@%d", id, s))
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// gotten is the body of a get answer without the provenance refs: the snapshots gave the references of the records an object came from, the views of the query
// schema give the references the attributes say (source_ref), which are what the evidence of each value names (ADR-0198).
func gotten(t *testing.T, d query.GetData) string {
	d.ProvenanceRefs = nil
	return show(t, d)
}
