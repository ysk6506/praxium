package savedquery

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

func idsOf(t *testing.T, res *queryexec.Result, err error) []string {
	t.Helper()
	if err != nil {
		t.Fatalf("the query failed: %v", err)
	}
	var out []string
	for _, r := range res.Rows {
		out = append(out, toText(r[0]))
	}
	slices.Sort(out)
	return out
}

func toText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	}
	return fmt.Sprint(v)
}

// [REQ-165] A caller whose rows are cut by the team reads the rows of the team through a saved query and an ad hoc one, and the edge definitions that are views
// of the scoped sets cut the same rows: it reaches no machine of another team and no edge to one.
func TestSavedQueriesAndEdgeDefinitionsAreCutByTheRowScope(t *testing.T) {
	w := newWorldScoped(t, true)
	defs := w.withDefs()
	ctx := context.Background()
	scope := model.NewRowScope(fxModelScoped(t, true).Registry, []model.ScopeRule{{Conditions: map[string][]string{"org.team": {"a"}}}})
	caller := queryexec.Caller{Account: "svc-1"}

	defs.put("edge_definition", "next-machine", edgeDoc("next-machine", chainEdge))
	if err := w.svc.ReconcileEdges(ctx); err != nil {
		t.Fatal(err)
	}
	if e, err := w.svc.Edge(ctx, "next-machine"); err != nil || e.KGs[0].State != EdgeOK {
		t.Fatalf("the edge is made in every set: %v %+v", err, e)
	}
	w.must(doc("all-machines", `SELECT id FROM machine ORDER BY id`))

	res, _, err := w.svc.Run(ctx, Call{ID: "all-machines", Grade: model.SensitivityOpen, Caller: caller})
	if got := idsOf(t, res, err); !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Fatalf("a caller with no scope reads every machine: %v", got)
	}
	res, _, err = w.svc.Run(ctx, Call{ID: "all-machines", Grade: model.SensitivityOpen, Caller: caller, Scope: scope})
	if got := idsOf(t, res, err); !slices.Equal(got, []string{"1", "2"}) {
		t.Errorf("a saved query reads the machines of the team: %v", got)
	}
	res, err = w.svc.RunAdHoc(ctx, AdHoc{Caller: queryexec.Caller{Account: "alice", Human: true, AdHoc: true}, Grade: model.SensitivityOpen, Scope: scope, SQL: `SELECT id FROM machine`})
	if got := idsOf(t, res, err); !slices.Equal(got, []string{"1", "2"}) {
		t.Errorf("an ad hoc query reads the machines of the team: %v", got)
	}
	ask := func(sc *model.RowScope, q string) []string {
		res, err := w.svc.RunAdHoc(ctx, AdHoc{Caller: queryexec.Caller{Account: "alice", Human: true, AdHoc: true}, Grade: model.SensitivityOpen, Scope: sc, SQL: q})
		return idsOf(t, res, err)
	}
	reach := `SELECT id FROM reachable(start => 1, edges => ARRAY['next_machine'])`
	if got := ask(nil, reach); !slices.Equal(got, []string{"2", "3"}) {
		t.Errorf("with no scope 1 reaches 2 and 3: %v", got)
	}
	if got := ask(scope, reach); !slices.Equal(got, []string{"2"}) {
		t.Errorf("with the scope of team a 1 reaches 2 and no machine of team b: %v", got)
	}
	if got := ask(scope, `SELECT dst FROM next_machine ORDER BY 1`); !slices.Equal(got, []string{"2"}) {
		t.Errorf("the edge view of a scoped caller holds the edges between machines it reads: %v", got)
	}
	// the definition goes: the view of the scoped set goes too
	delete(defs.items, "edge_definition/next-machine")
	if err := w.svc.ReconcileEdges(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.RunAdHoc(ctx, AdHoc{Caller: queryexec.Caller{Account: "alice", Human: true, AdHoc: true}, Grade: model.SensitivityOpen, Scope: scope, SQL: `SELECT dst FROM next_machine`}); err == nil {
		t.Error("the view of the scoped set stays after the definition went")
	}
}
