package kgsql

import (
	"context"
	"fmt"
	"sort"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The walk by numbers (ADR-0215) is the statement that asks each step only for the links and the objects of the numbers the step before reached. The statement it
// replaced joined the view of the objects at every step, and gave the answers the parity tests and the scope tests hold. This test asks both the same random questions
// over small random worlds, for a caller that reads everything and for one whose rows are cut by conditions, at the head and at older change numbers, and wants the
// same answer from them, page by page.

// pick is an element of the list drawn by the rng (the zero value of the type for an empty list).
func pick[T any](rng kernel.Rng, list []T) T {
	var zero T
	if len(list) == 0 {
		return zero
	}
	return list[int(rng.Uint64()%uint64(len(list)))]
}

// walkCase draws one question of the walk.
func (r *rig) walkCase(rng kernel.Rng, ids []string) query.NeighborsInput {
	in := query.NeighborsInput{Common: query.Common{KG: graph.MainAlias}, ObjectID: pick(rng, ids)}
	in.Direction = pick(rng, []string{"", query.DirOut, query.DirIn, query.DirBoth, query.DirBoth})
	in.MaxSteps = pick(rng, []int{0, 1, 2, 3, 3})
	var links, peers []string
	for _, lt := range r.reg.LinkTypes() {
		links = append(links, lt.Name)
	}
	for _, ot := range r.reg.ObjectTypes() {
		peers = append(peers, ot.Name)
	}
	if rng.Float64() < 0.3 {
		in.LinkTypes = []string{pick(rng, links)}
		if rng.Float64() < 0.5 {
			in.LinkTypes = append(in.LinkTypes, pick(rng, links))
		}
	}
	if rng.Float64() < 0.15 {
		in.Meanings = []string{string(pick(rng, model.Meanings()))}
	}
	if rng.Float64() < 0.25 {
		in.PeerTypes = []string{pick(rng, peers)}
	}
	in.View = pick(rng, []string{"", query.ViewAsDesigned, query.ViewAsObserved})
	in.Shape = pick(rng, []string{query.ShapeSummary, query.ShapeItems, query.ShapeItems})
	in.Limit = pick(rng, []int{0, 1, 3, 7, 100})
	if rng.Float64() < 0.3 {
		seq := 1 + int64(rng.Uint64()%uint64(max(r.head, 1)))
		in.ChangeSeq = &seq
	}
	return in
}

// sameWalk asks the old and the new statement the question, and the pages of it, and says where the answers differ.
func (r *rig) sameWalk(ctx context.Context, who kgread.Who, in query.NeighborsInput) (string, int) {
	pages := 0
	for {
		a, errA := r.rd.oldNeighbors(ctx, who, in)
		b, errB := r.rd.Neighbors(ctx, who, in)
		if (errA == nil) != (errB == nil) || (errA != nil && (kernel.CodeOf(errA) != kernel.CodeOf(errB) || errA.Error() != errB.Error())) {
			return fmt.Sprintf("the old statement says %v, the new one says %v", errA, errB), pages
		}
		if errA != nil {
			return "", pages
		}
		pages++
		x, y := show(r.t, a.Data)+show(r.t, a.Meta.ResultComplete), show(r.t, b.Data)+show(r.t, b.Meta.ResultComplete)
		if x != y {
			return around(x, y), pages
		}
		next := a.Meta.ResultComplete.NextCursor
		if next == nil || pages >= 6 {
			return "", pages
		}
		in.Cursor = *next
	}
}

// objectsOf is the number and the name of every object of the world, as the engine of the snapshots lists them.
func (r *rig) objectsOf(ctx context.Context) (ids []string, names map[string]string) {
	r.t.Helper()
	names = map[string]string{}
	common := query.Common{KG: graph.MainAlias}
	all, err := r.old.Find(ctx, query.FindInput{Common: common}, query.AllowAll())
	if err != nil {
		r.t.Fatal(err)
	}
	for _, c := range all.Data.CountsByType {
		in := query.FindInput{Common: common, ObjectType: c.ObjectType}
		in.Limit, in.Shape = query.MaxLimit, query.ShapeItems
		a, err := r.old.Find(ctx, in, query.AllowAll())
		if err != nil {
			r.t.Fatal(err)
		}
		for _, it := range a.Data.Items {
			names[it.ObjectID] = it.DisplayName
		}
	}
	for id := range names {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, names
}

// [REQ-165] The walk by numbers gives, for random questions over random small worlds, what the statement it replaced gave: for a caller that reads everything and for one
// whose rows are cut by conditions, with the filters of link types, meanings and peer types, either view, any number of steps and direction, at the head and at older
// change numbers, and on every page.
func TestTheWalkByNumbersGivesTheAnswersOfTheStatementItReplacedOverRandomWorlds(t *testing.T) {
	for _, seed := range []uint64{3, 2031} {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
			t.Parallel() // each seed has a database of its own (ADR-0247)
			r := newRigWith(t, seed, 700+int64(seed%7)*60, markName)
			ctx := context.Background()
			ids, names := r.objectsOf(ctx)
			if len(ids) < 50 {
				t.Fatalf("the world has %d objects", len(ids))
			}
			rng := kernel.NewSeededRng(seed)
			// the objects with links first, so that most walks have something to walk
			linked := r.linkedObjects(ctx, ids, 60)
			// the conditions: the names of a part of the objects, which cuts the world and the links between its parts
			var allowedNames []string
			seen := map[string]bool{}
			for _, id := range ids {
				if n := names[id]; rng.Float64() < 0.55 && !seen[n] {
					seen[n] = true
					allowedNames = append(allowedNames, n)
				}
			}
			sort.Strings(allowedNames)
			scoped := kgread.Who{Account: "tester", Grade: model.SensitivityConfidential,
				Scope: model.NewRowScope(r.reg, []model.ScopeRule{{Conditions: map[string][]string{"name": allowedNames}}})}
			pages, walked, answered := 0, 0, 0
			for i := 0; i < 50; i++ {
				who, count := everything, "everything"
				if i%4 == 3 {
					who, count = scoped, "scope"
				}
				in := r.walkCase(rng, append(append([]string{}, linked...), pick(rng, ids)))
				if diff, n := r.sameWalk(ctx, who, in); diff != "" {
					t.Errorf("case %d (%s) %+v: %s", i, count, in, diff)
				} else {
					pages += n
					walked++
					if n > 0 {
						answered++
					}
				}
			}
			if walked < 45 || answered < 35 || pages < answered {
				t.Fatalf("%d walks, %d answered, %d pages", walked, answered, pages)
			}
		})
	}
}

// linkedObjects are up to n of the objects that have a link, found by a walk of one step.
func (r *rig) linkedObjects(ctx context.Context, ids []string, n int) []string {
	r.t.Helper()
	var out []string
	for i := 0; i < len(ids) && len(out) < n; i += 3 {
		a, err := r.rd.Neighbors(ctx, everything, query.NeighborsInput{Common: query.Common{KG: graph.MainAlias}, ObjectID: ids[i], MaxSteps: 1})
		if err != nil {
			r.t.Fatal(err)
		}
		if len(a.Data.Groups) > 0 {
			out = append(out, ids[i])
		}
	}
	if len(out) == 0 {
		r.t.Fatal("no object has a link")
	}
	return out
}
