package kgsql

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/query"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// planNode is a node of the plan of EXPLAIN (ANALYZE, FORMAT JSON).
type planNode struct {
	Relation string     `json:"Relation Name"`
	Rows     float64    `json:"Actual Rows"`
	Loops    float64    `json:"Actual Loops"`
	Removed  float64    `json:"Rows Removed by Filter"`
	Plans    []planNode `json:"Plans"`
}

// rowsRead is how many rows the nodes that read the tables of the registry and of the links went through, each run of a node counted: what it gave and what its filter
// took out. It is what a statement costs that does not depend on the plan the planner happens to choose.
func (n planNode) rowsRead(tables ...string) float64 {
	total := 0.0
	for _, t := range tables {
		if n.Relation == t {
			total += (n.Rows + n.Removed) * n.Loops
		}
	}
	for _, c := range n.Plans {
		total += c.rowsRead(tables...)
	}
	return total
}

// readsOf runs the statement under EXPLAIN (ANALYZE, FORMAT JSON), as the caller would, and says how many rows of the registry and of the links it went through.
func (r *rig) readsOf(t *testing.T, ctx context.Context, tg Target, who kgread.Who, text string, args []any) float64 {
	t.Helper()
	var raw string
	r.inRole(t, ctx, tg, who, func(tx *sql.Tx) {
		// the tables of a small world are a few pages, which the planner reads whole whatever the statement asks: with that choice taken away the plan has to use the
		// indexes the statement can use, and what it reads is what the statement asks for
		if _, err := tx.ExecContext(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
			t.Fatal(err)
		}
		if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+text, args...).Scan(&raw); err != nil {
			t.Fatal(err)
		}
	})
	var plans []struct {
		Plan planNode `json:"Plan"`
		Init []planNode
	}
	if err := json.Unmarshal([]byte(raw), &plans); err != nil || len(plans) != 1 {
		t.Fatalf("the plan is not read: %v\n%s", err, raw)
	}
	return plans[0].Plan.rowsRead("object", "link")
}

// [REQ-165] A walk and a reach go through the rows of the objects and links they reach and not through every object and link of the KG: the number of rows the statement
// of a walk reads is a few times the items it gives, for a caller that reads everything and for one whose rows are cut by conditions, and the statement that was
// replaced read the whole registry at each step (ADR-0215).
func TestAWalkAndAReachReadTheRowsTheyReachAndNotTheWholeKG(t *testing.T) {
	pgconn.TestInParallel(t) // its own database; the tests that time a wait stay alone (ADR-0247)
	r := newRigWith(t, 9, 500, markName)
	ctx := context.Background()
	tg, err := r.rd.cfg.Resolve(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	ids, names := r.objectsOf(ctx)
	// a start with a few dozen items in two steps
	var start string
	var items int
	for _, id := range ids {
		in := query.NeighborsInput{Common: query.Common{KG: graph.MainAlias}, ObjectID: id, Direction: "both", MaxSteps: 2}
		a, err := r.rd.Neighbors(ctx, everything, in)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, g := range a.Data.Groups {
			n += g.Count
		}
		if n >= 20 && n <= 80 {
			start, items = id, n
			break
		}
	}
	if start == "" {
		t.Fatal("no object has 20 to 80 links within two steps")
	}
	// the conditions: the names of the objects around the start, and the names of every third object
	var allowed []string
	for i, id := range ids {
		if i%3 == 0 {
			allowed = append(allowed, names[id])
		}
	}
	allowed = append(allowed, names[start])
	around, err := r.rd.Neighbors(ctx, everything, query.NeighborsInput{Common: query.Common{KG: graph.MainAlias, Limit: query.MaxLimit, Shape: query.ShapeItems}, ObjectID: start, Direction: "both", MaxSteps: 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range around.Data.Items {
		allowed = append(allowed, it.PeerDisplayName)
	}
	sort.Strings(allowed)
	scoped := kgread.Who{Account: "tester", Grade: model.SensitivityConfidential,
		Scope: model.NewRowScope(r.reg, []model.ScopeRule{{Conditions: map[string][]string{"name": allowed}}})}
	registry := float64(len(ids))
	for _, c := range []struct {
		name string
		who  kgread.Who
	}{{"everything", everything}, {"scope", scoped}} {
		in := query.NeighborsInput{Common: query.Common{KG: graph.MainAlias, Limit: 100, Shape: query.ShapeItems}, ObjectID: start, Direction: "both", MaxSteps: 2}
		w, err := r.rd.planWalk(in)
		if err != nil {
			t.Fatal(err)
		}
		f, err := r.rd.begin(ctx, c.who, in.Common)
		if err != nil {
			t.Fatal(err)
		}
		b := &binder{}
		fresh := r.readsOf(t, ctx, tg, c.who, r.rd.walkSQL(f, in, w, b), b.args)
		t.Logf("%s: the walk of %d links goes through %.0f rows of the %.0f objects", c.name, items, fresh, registry)
		// for a caller whose rows are cut the statement has to be asked for the numbers: the judgement of the scope is made for each row the plan goes through, and the
		// statement it replaced went through the whole registry at each step. A caller that reads everything is planned as the sizes of the tables say, and in a world of a
		// few pages the planner reads them whole whatever the statement asks, so there it is logged and not asserted.
		if c.who.Scope != nil {
			if bound := 12 * float64(items+10); fresh > bound {
				t.Errorf("%s: the walk of %d links went through %.0f rows, more than %.0f", c.name, items, fresh, bound)
			}
		}
		// the reach statement: the objects it reaches are looked up by their numbers (what the function reads inside is not in the plan)
		stmt, args := queryexec.Reach{Ref: start, Edges: []string{r.anyLinkView(ctx, start)}, Direction: "both", MaxDepth: 3}.Statement()
		reach := r.readsOf(t, ctx, tg, c.who, stmt, args)
		t.Logf("%s: the reach goes through %.0f rows", c.name, reach)
		if bound := 12 * float64(items+10); c.who.Scope != nil && reach > bound {
			t.Errorf("%s: the reach went through %.0f rows, more than %.0f", c.name, reach, bound)
		}
	}
}

// anyLinkView is the view of a link type of the first link of the object.
func (r *rig) anyLinkView(ctx context.Context, start string) string {
	r.t.Helper()
	in := query.NeighborsInput{Common: query.Common{KG: graph.MainAlias, Limit: 1, Shape: query.ShapeItems}, ObjectID: start, Direction: "both", MaxSteps: 1}
	a, err := r.rd.Neighbors(ctx, everything, in)
	if err != nil || len(a.Data.Items) == 0 {
		r.t.Fatalf("no link at %s: %v", start, err)
	}
	return r.rd.ix.linkView[a.Data.Items[0].LinkType]
}

func (r *rig) admin(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("postgres", r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// inRole runs fn in a transaction the way the executor sets one up: in the role of the grade, with its search path and the row scope.
func (r *rig) inRole(t *testing.T, ctx context.Context, tg Target, who kgread.Who, fn func(tx *sql.Tx)) {
	t.Helper()
	adm := r.admin(t)
	tx, err := adm.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var role string
	if err := tx.QueryRowContext(ctx, `SELECT rolname FROM pg_roles WHERE rolname LIKE $1 AND has_schema_privilege(rolname, $2, 'USAGE')`,
		"%\\_"+fmt.Sprint(tg.No)+"\\_"+string(who.Grade), pgschema.QuerySchemaName(tg.No, model.SensitivityOpen, false)).Scan(&role); err != nil {
		t.Fatal(err)
	}
	path := pgschema.SearchPath(tg.No, who.Grade, false)
	if who.Scope != nil {
		path = pgschema.ScopedSearchPath(tg.No, who.Grade, false)
		if _, err := tx.ExecContext(ctx, `SELECT set_config('`+pgschema.RowScopeSetting+`', $1, true)`, who.Scope.Setting()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.ExecContext(ctx, "SET LOCAL ROLE "+pgschema.QuoteIdent(role)+"; SET LOCAL search_path = "+path+"; SET LOCAL work_mem = '64MB'; SET LOCAL max_parallel_workers_per_gather = 0"); err != nil {
		t.Fatal(err)
	}
	fn(tx)
}
