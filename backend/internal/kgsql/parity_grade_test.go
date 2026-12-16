package kgsql

import (
	"context"
	"fmt"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The built-in reads over the executor and the engine of the snapshots under a grade and a cut of types (ADR-0213, REQ-1238). The first parity test reads as a
// caller that reads everything; here the caller reads at open, restricted and confidential, and either every type or some types only (the reader over the
// scoped set of the schema and the engine of the snapshots are both made of the same grants), over every page of a list.
//
// The two differences that are meant (ADR-0213, the list of the known ones) are taken out of what is compared: the engine of the snapshots gives an attribute above
// the grade as a masked one and the reader leaves it out (REQ-253), and the engine of the snapshots says whether something was hidden (meta.hidden) while the
// reader says nothing of it (REQ-590); a walk of more than one step of a caller whose rows are cut goes on through a hidden object in the engine of the snapshots
// (via_hidden) and stops at it in the reader (ADR-0204 decision 4), so the walks are compared in one step.

// [REQ-1238] Find, get and neighbors give the same answer on both engines for a caller of each grade, who reads every type or some of them, on every page.
func TestTheBuiltInReadsAgreeAtEveryGradeOnSomeTypesAndOnEveryPage(t *testing.T) {
	pgconn.TestInParallel(t) // its own database; the tests that time a wait stay alone (ADR-0247)
	r := newRigWith(t, 9, 500, markName)
	ctx := context.Background()
	common := query.Common{KG: graph.MainAlias}
	all, err := r.old.Find(ctx, query.FindInput{Common: common}, query.AllowAll())
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Data.CountsByType) < 4 {
		t.Fatalf("the world has %d types", len(all.Data.CountsByType))
	}
	var named []string
	for _, c := range all.Data.CountsByType[:2] {
		named = append(named, c.ObjectType)
	}
	hidden := all.Data.CountsByType[len(all.Data.CountsByType)-1].ObjectType
	sets := []struct {
		name  string
		types []string
	}{{"every type", nil}, {"some types", named}}
	compared := 0
	for _, grade := range []model.Sensitivity{model.SensitivityOpen, model.SensitivityRestricted, model.SensitivityConfidential} {
		for _, set := range sets {
			name := fmt.Sprintf("%s, %s", grade, set.name)
			var sel []query.Selector
			var rules []model.ScopeRule
			for _, n := range set.types {
				sel = append(sel, query.Selector{Kind: "type", Ref: n})
				rules = append(rules, model.ScopeRule{Types: []model.ScopeSelector{{Kind: "type", Ref: n}}})
			}
			filter := query.NewGrants(r.reg, len(set.types) == 0, query.Grant{Types: sel, Max: grade})
			who := kgread.Who{Account: "tester", Grade: grade}
			if len(set.types) > 0 {
				who.Scope = model.NewRowScope(r.reg, rules)
			}
			same := func(what string, old, got func() (string, error)) {
				t.Helper()
				if r.same(name+": "+what, old, got) {
					compared++
				}
			}
			findIn := query.FindInput{Common: common}
			same("find all", func() (string, error) {
				a, err := r.old.Find(ctx, findIn, filter)
				return show(t, a.Data) + show(t, a.Meta.ResultComplete.Total), err
			}, func() (string, error) {
				a, err := r.rd.Find(ctx, who, findIn)
				return show(t, a.Data) + show(t, a.Meta.ResultComplete.Total), err
			})
			// every page of the types the caller reads and of one it does not
			var someone, other string
			for _, c := range append(append([]query.TypeCount(nil), all.Data.CountsByType[:2]...), query.TypeCount{ObjectType: hidden}) {
				var oldCur, newCur *string
				for page := 0; page < 4; page++ {
					in := query.FindInput{Common: common, ObjectType: c.ObjectType}
					in.Limit, in.Shape = 7, query.ShapeItems
					inOld, inNew := in, in
					if oldCur != nil {
						inOld.Cursor = *oldCur
					}
					if newCur != nil {
						inNew.Cursor = *newCur
					}
					var gotOld, gotNew query.Answer[query.FindData]
					same(fmt.Sprintf("find %s page %d", c.ObjectType, page), func() (string, error) {
						var err error
						gotOld, err = r.old.Find(ctx, inOld, filter)
						return show(t, gotOld.Data) + show(t, gotOld.Meta.ResultComplete.Total) + show(t, gotOld.Meta.ResultComplete.Truncated), err
					}, func() (string, error) {
						var err error
						gotNew, err = r.rd.Find(ctx, who, inNew)
						return show(t, gotNew.Data) + show(t, gotNew.Meta.ResultComplete.Total) + show(t, gotNew.Meta.ResultComplete.Truncated), err
					})
					if someone == "" && len(gotOld.Data.Items) > 0 {
						someone = gotOld.Data.Items[0].ObjectID
					}
					if other == "" && len(set.types) > 0 && c.ObjectType == hidden && len(gotNew.Data.Items) == 0 {
						other = "hidden type read as empty"
					}
					oldCur, newCur = gotOld.Meta.ResultComplete.NextCursor, gotNew.Meta.ResultComplete.NextCursor
					if oldCur == nil || newCur == nil {
						if (oldCur == nil) != (newCur == nil) {
							t.Errorf("%s: find %s page %d: one engine has another page and the other has not", name, c.ObjectType, page)
						}
						break
					}
				}
			}
			if someone == "" {
				t.Fatalf("%s: the caller read no object", name)
			}
			if len(set.types) > 0 && other == "" {
				t.Errorf("%s: a type the caller does not read was not read as empty", name)
			}
			// get: what the caller reads of one object. The reader leaves out an attribute above the grade, the engine of the snapshots masks it.
			get := query.GetInput{Common: common, ObjectID: someone, Include: []string{query.IncludeAttributes, query.IncludeIdentifiers, query.IncludeLinkCounts}}
			same("get", func() (string, error) {
				a, err := r.old.Get(ctx, get, filter)
				kept := a.Data.Attributes[:0:0]
				for _, at := range a.Data.Attributes {
					if !at.Masked {
						kept = append(kept, at)
					}
				}
				a.Data.Attributes = kept
				return gotten(t, a.Data), err
			}, func() (string, error) { a, err := r.rd.Get(ctx, who, get); return gotten(t, a.Data), err })
			// neighbors in one step. The whole list is compared: with a limit below its length the engines keep different links of it (the order they
			// cut by differs, ADR-0213), which find's cursors do not have.
			for _, dir := range []string{"out", "in", "both"} {
				in := query.NeighborsInput{Common: common, ObjectID: someone, Direction: dir, MaxSteps: 1}
				in.Limit, in.Shape = query.MaxLimit, query.ShapeItems
				same("neighbors "+dir, func() (string, error) {
					a, err := r.old.Neighbors(ctx, in, filter)
					return walked(t, a.Data, 1), err
				}, func() (string, error) {
					a, err := r.rd.Neighbors(ctx, who, in)
					return walked(t, a.Data, 1), err
				})
			}
		}
	}
	if compared < 40 {
		t.Fatalf("only %d answers were compared", compared)
	}
}
