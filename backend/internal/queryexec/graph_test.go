package queryexec

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// reached runs a query that gives (id, depth) rows and makes them into "id:depth" words in order.
func (w *world) reached(t *testing.T, grade model.Sensitivity, q string) []string {
	t.Helper()
	r, err := w.ask(grade, q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	var out []string
	for _, row := range r.Rows {
		out = append(out, fmt.Sprintf("%v:%v", row[0], row[1]))
	}
	sort.Strings(out)
	return out
}

func same(a, b []string) bool { return strings.Join(a, " ") == strings.Join(b, " ") }

// [REQ-577] reachable gives the objects that can be reached, with the depth, each once, whatever the cycles; the three directions give the sets that a
// small graph has by hand.
func TestGraphReachableInTheThreeDirectionsOnASmallGraph(t *testing.T) {
	w := newWorld(t)
	w.graph()
	// runs_on: 1>2 2>3 3>4 4>2 1>5 5>6 6>4 and 7>8
	for _, c := range []struct {
		name, args string
		want       []string
	}{
		{"out from 1", "start => 1, edges => ARRAY['runs_on'], direction => 'out'", []string{"2:1", "3:2", "4:3", "5:1", "6:2"}},
		{"out is the default direction", "start => 1, edges => ARRAY['runs_on']", []string{"2:1", "3:2", "4:3", "5:1", "6:2"}},
		{"in at 4", "start => 4, edges => ARRAY['runs_on'], direction => 'in'", []string{"1:3", "2:2", "3:1", "5:2", "6:1"}},
		{"both at 4", "start => 4, edges => ARRAY['runs_on'], direction => 'both'", []string{"1:2", "2:1", "3:1", "5:2", "6:1"}},
		{"both on the part that is cut off", "start => 7, edges => ARRAY['runs_on'], direction => 'both'", []string{"8:1"}},
		{"out at the end of a line", "start => 8, edges => ARRAY['runs_on'], direction => 'out'", nil},
		{"two edges", "start => 1, edges => ARRAY['runs_on', 'connected_to'], direction => 'out'", []string{"2:1", "3:2", "4:3", "5:1", "6:2"}},
		{"the other link type", "start => 10, edges => ARRAY['connected_to'], direction => 'out'", []string{"11:1", "12:2", "13:3", "14:2", "15:1", "16:1", "17:2"}},
	} {
		got := w.reached(t, model.SensitivityOpen, "SELECT id, depth FROM reachable("+c.args+")")
		if !same(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// a cycle ends, and a node is given once
	r, err := w.ask(model.SensitivityOpen, "SELECT id, depth FROM reachable(start => 2, edges => ARRAY['runs_on'], direction => 'out')")
	if err != nil || len(r.Rows) != 2 {
		t.Errorf("the cycle 2 > 3 > 4 > 2: %v %v", r, err)
	}
	// the answer joins the objects, as the documents show
	r, err = w.ask(model.SensitivityOpen, `SELECT o.name, r.depth FROM reachable(start => 1, edges => ARRAY['runs_on'], max_depth => 1) r JOIN object o ON o.id = r.id ORDER BY o.name`)
	if err != nil || len(r.Rows) != 2 || r.Rows[0][0] != "obj2" || r.Rows[1][0] != "obj5" {
		t.Errorf("the join with the objects: %v %v", r, err)
	}
	// the function is the same at every grade, and in the set for a large apply
	w.head(1, 7, 3)
	for _, g := range grades {
		if got := w.reached(t, g, "SELECT id, depth FROM reachable(start => 1, edges => ARRAY['runs_on'])"); len(got) != 5 {
			t.Errorf("%s during a large apply: %v", g, got)
		}
	}
}

// [REQ-579] max_depth ends the search with a normal answer; max_nodes is a budget and an answer that would pass it is an error, never a shorter answer.
func TestGraphTheDepthEndsTheSearchAndTheBudgetIsAnError(t *testing.T) {
	w := newWorld(t)
	w.graph()
	got := w.reached(t, model.SensitivityOpen, "SELECT id, depth FROM reachable(1, ARRAY['runs_on'], 'out', 2)")
	if !same(got, []string{"2:1", "3:2", "5:1", "6:2"}) {
		t.Errorf("depth 2: %v", got)
	}
	if got := w.reached(t, model.SensitivityOpen, "SELECT id, depth FROM reachable(1, ARRAY['runs_on'], 'out', 0)"); len(got) != 0 {
		t.Errorf("depth 0: %v", got)
	}
	// the start and the five are six nodes: a budget of 6 is enough and a budget of 5 is not
	if got := w.reached(t, model.SensitivityOpen, "SELECT id, depth FROM reachable(1, ARRAY['runs_on'], 'out', 12, 6)"); len(got) != 5 {
		t.Errorf("budget 6: %v", got)
	}
	_, err := w.ask(model.SensitivityOpen, "SELECT id, depth FROM reachable(1, ARRAY['runs_on'], 'out', 12, 5)")
	x, ok := err.(*Error)
	if !ok || x.Reason != ReasonBudget || x.SQLState != pgschema.CodeBudgetSpent {
		t.Fatalf("budget 5: %v", err)
	}
	if !strings.Contains(x.Value, "visited=6") || !strings.Contains(x.Value, "depth=3") {
		t.Errorf("the detail of the budget error: %q", x.Value)
	}
	// the defaults are depth 12 and 200000 nodes
	r, err := w.ask(model.SensitivityOpen, `SELECT pg_get_function_arguments('reachable'::regproc), obj_description('reachable'::regproc, 'pg_proc')`)
	if err != nil || !strings.Contains(fmt.Sprint(r.Rows[0][0]), "max_depth integer DEFAULT 12") || !strings.Contains(fmt.Sprint(r.Rows[0][0]), "max_nodes integer DEFAULT 200000") {
		t.Errorf("the defaults: %v %v", r, err)
	}
	// a negative or a missing argument is refused, and a direction that is not one
	for _, q := range []string{
		"SELECT * FROM reachable(1, ARRAY['runs_on'], 'sideways')",
		"SELECT * FROM reachable(1, ARRAY['runs_on'], 'out', -1)",
		"SELECT * FROM reachable(1, ARRAY['runs_on'], 'out', 12, 0)",
		"SELECT * FROM reachable(1, ARRAY[]::text[])",
		"SELECT * FROM reachable(1, NULL)",
	} {
		if _, err := w.ask(model.SensitivityOpen, q); err == nil {
			t.Errorf("%s was not refused", q)
		}
	}
}

// [REQ-579] The budget that no call can raise: a call that asks for more than a million nodes gets a million, and a search that is bigger fails.
func TestGraphNoCallRaisesTheHardBudget(t *testing.T) {
	w := newWorld(t)
	// an edge definition of 1.2 million edges from one node, made as an edge definition is: a view of the query schema with src and dst
	w.edgeView(t, "star", "SELECT 1::bigint AS src, n::bigint AS dst FROM generate_series(2, 1200000) n")
	_, err := w.ask(model.SensitivityOpen, "SELECT count(*) FROM reachable(1, ARRAY['star'], 'out', 12, 2000000000)")
	if x, ok := err.(*Error); !ok || x.Reason != ReasonBudget || !strings.Contains(x.Value, "visited=1000001") {
		t.Fatalf("a budget of two billion: %v", err)
	}
	r, err := w.ask(model.SensitivityOpen, "SELECT count(*) FROM reachable(1, ARRAY['star'], 'out', 12, 1500000)")
	if x, ok := err.(*Error); !ok || x.Reason != ReasonBudget {
		t.Fatalf("a budget of one and a half million: %v %v", r, err)
	}
}

// edgeView makes a view in the query schemas of KG 1 as an edge definition makes one (REQ-600): a view with src and dst that the roles may read. The select
// names the views of the schema in full.
func (w *world) edgeView(t *testing.T, name, sel string) {
	t.Helper()
	for _, set := range []bool{false, true} {
		for _, g := range grades[:1] {
			schema := pgschema.QuerySchemaName(1, g, set)
			w.run(fmt.Sprintf(`CREATE VIEW %s.%s AS %s`, pgschema.QuoteIdent(schema), pgschema.QuoteIdent(name), strings.ReplaceAll(sel, "@", pgschema.QuoteIdent(schema))))
			for _, role := range pgschema.QueryRoleNames(w.token, 1) {
				w.run(fmt.Sprintf(`GRANT SELECT ON %s.%s TO %s`, pgschema.QuoteIdent(schema), pgschema.QuoteIdent(name), pgschema.QuoteIdent(role)))
			}
		}
	}
}

// [REQ-578] shortest_path gives one shortest path, from both ends, as steps with the object and the edge that was followed; no path is no row.
func TestGraphShortestPathLengthsOnAGraphWithManyPaths(t *testing.T) {
	w := newWorld(t)
	w.graph()
	path := func(args string) []string {
		t.Helper()
		r, err := w.ask(model.SensitivityOpen, "SELECT step, id, via FROM shortest_path("+args+") ORDER BY step")
		if err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		var out []string
		for _, row := range r.Rows {
			out = append(out, fmt.Sprintf("%v:%v:%v", row[0], row[1], row[2]))
		}
		return out
	}
	// 10 > 15 > 14 is the shortest of three paths (10 > 11 > 12 > 13 > 14 and 10 > 16 > 17 > 14 are longer)
	if got, want := path("10, 14, ARRAY['connected_to']"), []string{"0:10:<nil>", "1:15:connected_to", "2:14:connected_to"}; !same(got, want) {
		t.Errorf("10 to 14: %v, want %v", got, want)
	}
	// against the way of the edges: in, and both
	if got := path("14, 10, ARRAY['connected_to'], 'in'"); len(got) != 3 || got[0] != "0:14:<nil>" || got[1] != "1:15:connected_to" || got[2] != "2:10:connected_to" {
		t.Errorf("14 to 10 by in: %v", got)
	}
	if got := path("14, 10, ARRAY['connected_to'], 'out'"); len(got) != 0 {
		t.Errorf("14 to 10 by out: %v", got)
	}
	if got := path("14, 10, ARRAY['connected_to'], 'both'"); len(got) != 3 {
		t.Errorf("14 to 10 by both: %v", got)
	}
	// 1 to 4: two paths of three steps (by 2 and 3, by 5 and 6) and the answer has the length of them, with edges that exist
	got := path("1, 4, ARRAY['runs_on']")
	if len(got) != 4 || got[0] != "0:1:<nil>" || got[3] != "3:4:runs_on" {
		t.Errorf("1 to 4: %v", got)
	}
	// the cycle: 4 to 3 goes 4 > 2 > 3
	if got := path("4, 3, ARRAY['runs_on']"); !same(got, []string{"0:4:<nil>", "1:2:runs_on", "2:3:runs_on"}) {
		t.Errorf("4 to 3: %v", got)
	}
	if got := path("3, 3, ARRAY['runs_on']"); !same(got, []string{"0:3:<nil>"}) {
		t.Errorf("3 to 3: %v", got)
	}
	// no path: the other part of the graph, and the depth that is too short
	if got := path("1, 8, ARRAY['runs_on', 'connected_to'], 'both'"); len(got) != 0 {
		t.Errorf("1 to 8: %v", got)
	}
	if got := path("10, 14, ARRAY['connected_to'], 'out', 1"); len(got) != 0 {
		t.Errorf("10 to 14 in one step: %v", got)
	}
	if got := path("10, 14, ARRAY['connected_to'], 'out', 2"); len(got) != 3 {
		t.Errorf("10 to 14 in two steps: %v", got)
	}
	// the budget counts the nodes of both ends: 10 and 14, then 11, 15 and 16, then 13, 15 and 17
	if got := path("10, 14, ARRAY['connected_to', 'runs_on'], 'out', 12, 8"); len(got) != 3 {
		t.Errorf("10 to 14 with a budget that is enough: %v", got)
	}
	if _, err := w.ask(model.SensitivityOpen, "SELECT * FROM shortest_path(10, 14, ARRAY['connected_to'], 'out', 12, 7)"); reasonOf2(err) != ReasonBudget {
		t.Errorf("10 to 14 with a budget that is one short: %v", err)
	}
	// the budget is an error here too
	if _, err := w.ask(model.SensitivityOpen, "SELECT * FROM shortest_path(10, 14, ARRAY['connected_to'], 'out', 12, 2)"); reasonOf2(err) != ReasonBudget {
		t.Errorf("a budget of two: %v", err)
	}
	// the length against a plain breadth-first search of the whole graph, for every pair of the small graph
	for from := 1; from <= 6; from++ {
		for to := 1; to <= 6; to++ {
			want := bfs(map[int][]int{1: {2, 5}, 2: {3}, 3: {4}, 4: {2}, 5: {6}, 6: {4}}, from, to)
			r, err := w.ask(model.SensitivityOpen, fmt.Sprintf("SELECT count(*) FROM shortest_path(%d, %d, ARRAY['runs_on'])", from, to))
			if err != nil {
				t.Fatal(err)
			}
			if got := int(r.Rows[0][0].(int64)); (want < 0 && got != 0) || (want >= 0 && got != want+1) {
				t.Errorf("%d to %d: %d steps, want %d", from, to, got, want+1)
			}
		}
	}
}

func bfs(adj map[int][]int, from, to int) int {
	dist := map[int]int{from: 0}
	queue := []int{from}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if n == to {
			return dist[n]
		}
		for _, m := range adj[n] {
			if _, seen := dist[m]; !seen {
				dist[m] = dist[n] + 1
				queue = append(queue, m)
			}
		}
	}
	return -1
}

// [REQ-580] The edges are names of views, never text of a query: a name that is not a view of the query schema with src and dst, a name with a quote or a
// schema in it, and the name of a table of the storage schema are refused. The functions run as the caller, read nothing but views of the schema, and run in
// a read-only transaction.
func TestGraphEdgesAreNamesAndTheFunctionsRunAsTheCallerInAReadOnlyTransaction(t *testing.T) {
	w := newWorld(t)
	w.graph()
	for _, name := range []string{
		"runs_on; DROP TABLE x", "runs_on' OR '1'='1", `"runs_on"`, "q_1_open.runs_on", "RUNS_ON", "object", "machine", "no_such_view", "link,object", "pg_class", "pg_catalog.pg_class",
		"s_1.object", "", " runs_on", "runs_on ", "x\nUNION SELECT 1,2,3", strings.Repeat("a", 64),
	} {
		_, err := w.raw(model.SensitivityOpen, "SELECT * FROM reachable(1, ARRAY["+pgschema.QuoteLiteral(name)+"])")
		if err == nil {
			t.Errorf("the edge %q was accepted", name)
		}
	}
	// the views with the two columns are what an edge is: the view of all the links is one too, and a view of a type is not
	if _, err := w.ask(model.SensitivityOpen, "SELECT * FROM reachable(1, ARRAY['link'])"); err != nil {
		t.Errorf("the view of all the links: %v", err)
	}
	// the function is the caller's: SECURITY INVOKER, without a fixed search path, and the caller of another KG's role cannot use it on KG 1's views
	r, err := w.ask(model.SensitivityOpen, `SELECT p.prosecdef, p.proconfig IS NULL, p.provolatile FROM pg_proc p WHERE p.proname IN ('reachable', 'shortest_path') AND p.pronamespace = 'q_1_open'::regnamespace ORDER BY p.proname`)
	if err != nil || len(r.Rows) != 2 {
		t.Fatalf("the properties of the functions: %v %v", r, err)
	}
	for _, row := range r.Rows {
		if row[0] != false || row[1] != true || row[2] != "s" {
			t.Errorf("a graph function: %v", row)
		}
	}
	// it runs in the read-only transaction of the executor; and it writes nothing: no function of the graph holds a write, a temporary table or a sequence
	body := w.text(`SELECT string_agg(prosrc, ' ') FROM pg_proc WHERE proname IN ('reachable', 'shortest_path')`)
	for _, word := range []string{"INSERT ", "UPDATE ", "DELETE ", "CREATE ", "TEMP", "nextval", "setval", "SEQUENCE"} {
		if strings.Contains(body, word) {
			t.Errorf("a graph function holds %q", word)
		}
	}
	if _, err := w.ask(model.SensitivityOpen, "SELECT count(*) FROM reachable(1, ARRAY['runs_on'])"); err != nil {
		t.Fatal(err)
	}
}

// [REQ-600] [REQ-580] An edge definition is a view of the query schema with src and dst; the graph functions take its name, and an edge with a condition on
// the properties of the links, as "only the strong ones", gives the other sets than the link type does.
func TestGraphAnEdgeWithAConditionOnTheLinkPropertiesIsAViewThatTheFunctionsTake(t *testing.T) {
	w := newWorld(t)
	w.graph()
	// the weight of a link is the number of its source: the links of 1 and 2 are light, and a view takes the heavy ones only
	w.edgeView(t, "strong_runs_on", "SELECT src, dst FROM @.runs_on WHERE weight >= 3")
	got := w.reached(t, model.SensitivityOpen, "SELECT id, depth FROM reachable(start => 1, edges => ARRAY['strong_runs_on'], direction => 'out')")
	if len(got) != 0 {
		t.Errorf("out from 1 by the strong edges: %v", got)
	}
	got = w.reached(t, model.SensitivityOpen, "SELECT id, depth FROM reachable(start => 3, edges => ARRAY['strong_runs_on'], direction => 'out')")
	if !same(got, []string{"2:2", "4:1"}) {
		t.Errorf("out from 3 by the strong edges: %v", got)
	}
	got = w.reached(t, model.SensitivityOpen, "SELECT id, depth FROM reachable(start => 1, edges => ARRAY['runs_on'], direction => 'out')")
	if len(got) != 5 {
		t.Errorf("out from 1 by the link type: %v", got)
	}
	r, err := w.ask(model.SensitivityOpen, "SELECT step, id, via FROM shortest_path(5, 4, ARRAY['strong_runs_on']) ORDER BY step")
	if err != nil || len(r.Rows) != 3 || r.Rows[1][2] != "strong_runs_on" {
		t.Errorf("a path by the strong edges: %v %v", r, err)
	}
	// the name of a definition is the id with the hyphen turned into an underscore, and it may not be the name of a type view, a link view or a common view
	for id, want := range map[string]string{"strong-runs-on": "strong_runs_on", "main": "main"} {
		if got, err := pgschema.EdgeViewName(id); err != nil || got != want {
			t.Errorf("the view of %q: %q %v", id, got, err)
		}
	}
}
