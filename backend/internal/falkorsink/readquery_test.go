package falkorsink

import (
	"context"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The read of a person's query (ADR-0207): GRAPH.RO_QUERY with the timeout and the compact form, values decoded to JSON, rows cut at the limit,
// parameters sent as literals, and nothing read out of the words of an error.

func graphWithANode(t *testing.T, f *Fake, c *Client) {
	t.Helper()
	row := map[string]any{"id": "n1", "props": map[string]any{"praxium_id": "n1", "praxium_name": "srv-01"}}
	if err := c.Query(context.Background(), "g", nodeSetQuery("`Server`"), map[string]any{"rows": []any{row}}); err != nil {
		t.Fatal(err)
	}
}

// [REQ-1181]
func TestAReadQueryIsSentAsROQueryWithTheTimeoutAndTheCompactFlagAndItsParametersAsLiterals(t *testing.T) {
	f := NewFake(t, "", "")
	c := fakeClient(t, f)
	graphWithANode(t, f, c)
	f.SetReader(func(graph, query string, params map[string]any) (FakeResult, string) {
		if graph != "g" || query != "MATCH (n) WHERE n.praxium_name = $name AND n.n > $min RETURN n.praxium_name AS name, n.n" || params["name"] != "srv-01" || params["min"] != float64(2) {
			t.Errorf("the query reached the server as %q %#v", query, params)
		}
		return FakeResult{Columns: []string{"name", "n.n"}, Rows: [][]any{{"srv-01", 3}}}, ""
	})
	res, err := c.ReadQuery(context.Background(), "g", "MATCH (n) WHERE n.praxium_name = $name AND n.n > $min RETURN n.praxium_name AS name, n.n",
		map[string]any{"name": "srv-01", "min": float64(2)}, 10, 1500*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Columns, []string{"name", "n.n"}) || !reflect.DeepEqual(res.Rows, [][]any{{"srv-01", int64(3)}}) || res.Truncated {
		t.Fatalf("the result is %#v", res)
	}
	sent := f.ROQueries()
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "GRAPH.RO_QUERY g CYPHER ") || !strings.Contains(sent[0], "min=2.0") || !strings.HasSuffix(sent[0], " TIMEOUT 1500 --compact") {
		t.Fatalf("what was sent: %q", sent)
	}
	for _, l := range f.Log() {
		if strings.HasPrefix(l, "GRAPH.QUERY") && strings.Contains(l, "RETURN n.praxium_name") {
			t.Fatalf("a read went through GRAPH.QUERY: %q", l)
		}
	}
}

// A node, a relationship, a path, a point, a map, a list, null, a float that is not finite: each becomes a value of JSON, and the names of labels,
// types and properties come from the lists of the server.
//
// [REQ-1181]
func TestEveryKindOfValueOfAnAnswerBecomesAValueOfJSON(t *testing.T) {
	f := NewFake(t, "", "")
	c := fakeClient(t, f)
	graphWithANode(t, f, c)
	node := FakeNodeValue{ID: 7, Labels: []string{"Server", "Asset"}, Props: map[string]any{"praxium_id": "n1", "power": 450.5, "tags": []any{"a", "b"}}}
	edge := FakeEdgeValue{ID: 9, Src: 7, Dst: 8, Type: "LOCATED_IN", Props: map[string]any{"position_u": 12}}
	f.SetReader(func(string, string, map[string]any) (FakeResult, string) {
		return FakeResult{Columns: []string{"n", "e", "p", "pt", "m", "l", "z", "f", "b", "inf"}, Rows: [][]any{{
			node, edge, []any{node, edge, node}, FakePoint{Lat: 37.5, Lon: 127}, map[string]any{"k": 1, "s": "x"}, []any{1, "two", 3.5, nil}, nil, 2.0, true, math.Inf(1),
		}}}, ""
	})
	res, err := c.ReadQuery(context.Background(), "g", "MATCH (n) RETURN n", nil, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	row := res.Rows[0]
	wantNode := map[string]any{"_type": "node", "id": int64(7), "labels": []any{"Server", "Asset"},
		"properties": map[string]any{"praxium_id": "n1", "power": 450.5, "tags": []any{"a", "b"}}}
	if !reflect.DeepEqual(row[0], wantNode) {
		t.Errorf("the node is %#v", row[0])
	}
	wantEdge := map[string]any{"_type": "relationship", "id": int64(9), "type": "LOCATED_IN", "src": int64(7), "dst": int64(8), "properties": map[string]any{"position_u": int64(12)}}
	if !reflect.DeepEqual(row[1], wantEdge) {
		t.Errorf("the relationship is %#v", row[1])
	}
	if !reflect.DeepEqual(row[2], []any{wantNode, wantEdge, wantNode}) {
		t.Errorf("the list is %#v", row[2])
	}
	if !reflect.DeepEqual(row[3], map[string]any{"_type": "point", "latitude": 37.5, "longitude": float64(127)}) {
		t.Errorf("the point is %#v", row[3])
	}
	if !reflect.DeepEqual(row[4], map[string]any{"k": int64(1), "s": "x"}) || !reflect.DeepEqual(row[5], []any{int64(1), "two", 3.5, nil}) {
		t.Errorf("the map and the list are %#v %#v", row[4], row[5])
	}
	if row[6] != nil || row[7] != 2.0 || row[8] != true || row[9] != "inf" {
		t.Errorf("null, float, bool and infinity are %#v %#v %#v %#v", row[6], row[7], row[8], row[9])
	}
}

// Decoding a hand-written reply, in the compact form, with a path and a type the client does not know: the unknown is said, not guessed.
//
// [REQ-1181]
func TestAHandWrittenCompactReplyIsDecodedAndAnUnknownTypeIsSaid(t *testing.T) {
	names := &nameTables{have: [3]bool{true, true, true}, labels: []string{"L"}, rels: []string{"R"}, pk: []string{"k"}}
	str := func(s string) []any { return []any{int64(2), s} }
	node := []any{int64(8), []any{int64(3), []any{int64(0)}, []any{[]any{int64(0), int64(2), "v"}}}}
	edge := []any{int64(7), []any{int64(4), int64(0), int64(3), int64(5), []any{}}}
	path := []any{int64(9), []any{[]any{int64(6), []any{node}}, []any{int64(6), []any{edge}}}}
	reply := []any{
		[]any{[]any{int64(1), "a"}, []any{int64(1), "b"}, []any{int64(1), "c"}},
		[]any{[]any{str("x"), path, []any{int64(99), "?"}}, []any{str("y"), []any{int64(1), nil}, []any{int64(5), "-inf"}}},
		[]any{"Cached execution: 0"},
	}
	res, err := decodeRead(reply, 1, names)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || len(res.Rows) != 1 || !reflect.DeepEqual(res.Columns, []string{"a", "b", "c"}) {
		t.Fatalf("the rows are cut at the limit: %#v", res)
	}
	p := res.Rows[0][1].(map[string]any)
	if p["_type"] != "path" || len(p["nodes"].([]any)) != 1 || len(p["relationships"].([]any)) != 1 {
		t.Errorf("the path is %#v", p)
	}
	if got := res.Rows[0][2]; !reflect.DeepEqual(got, map[string]any{"_type": "unsupported", "code": int64(99)}) {
		t.Errorf("an unknown type is %#v", got)
	}
	for _, bad := range []any{"x", []any{}, []any{[]any{}, "x"}, []any{[]any{}, []any{[]any{[]any{int64(3), "1"}}}}} {
		if _, err := decodeRead(bad, 5, names); err == nil && !reflect.DeepEqual(bad, []any{}) {
			t.Errorf("%#v is not a reply of a query", bad)
		}
	}
	if res, err := decodeRead([]any{[]any{"Nodes created: 0"}}, 5, names); err != nil || len(res.Rows) != 0 {
		t.Errorf("a reply of one part is a query that returned nothing: %#v %v", res, err)
	}
}

// A list of names that is too short is no reason to fail: the number is said instead.
//
// [REQ-1181]
func TestANameThatTheListsDoNotHaveIsSaidAsANumber(t *testing.T) {
	names := &nameTables{have: [3]bool{true, true, true}}
	v, err := decodeValue(vNode, []any{int64(1), []any{int64(2)}, []any{[]any{int64(4), int64(3), int64(5)}}}, names, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := v.(map[string]any)
	if !reflect.DeepEqual(n["labels"], []any{"label#2"}) || !reflect.DeepEqual(n["properties"], map[string]any{"key#4": int64(5)}) {
		t.Errorf("the node is %#v", n)
	}
}

// A server that will not run the query (a write on a read-only call, a time out, a missing permission) is an error that says what the server said,
// scrubbed of the password and cut; a graph that is not there is told from the list of the graphs, and its error words are not read.
//
// [REQ-1181][REQ-1182]
func TestTheErrorsOfAReadAreErrorsOfTheQueryAndTheMissingGraphComesFromTheList(t *testing.T) {
	for _, style := range []FakeStyle{FakeC4, FakeRust6, FakeSilent} {
		f := NewFake(t, "", "")
		f.SetStyle(style)
		c := fakeClient(t, f)
		graphWithANode(t, f, c)
		f.SetReader(func(string, string, map[string]any) (FakeResult, string) { return FakeResult{}, "ERR Query timed out" })
		_, err := c.ReadQuery(context.Background(), "g", "MATCH (n) RETURN n", nil, 10, time.Second)
		if kernel.CodeOf(err) != CodeQuery {
			t.Errorf("%s: a timeout of the server is %v", style.Name, err)
		}
		f.SetFault(FaultOn("GRAPH.RO_QUERY", "", FakeNoPerm("graph.ro_query")))
		_, err = c.ReadQuery(context.Background(), "g", "MATCH (n) RETURN n", nil, 10, time.Second)
		if kernel.CodeOf(err) != CodeQuery || !strings.Contains(err.Error(), "NOPERM") {
			t.Errorf("%s: a missing permission is %v", style.Name, err)
		}
		f.SetFault(nil)
		props, found, err := c.MetaRead(context.Background(), "nothere")
		if err != nil || found || props != nil {
			t.Errorf("%s: a graph that is not there has no meta: %v %v %v", style.Name, props, found, err)
		}
		if props, found, err = c.MetaRead(context.Background(), "g"); err != nil || found {
			t.Errorf("%s: a graph without a meta node has none: %v %v %v", style.Name, props, found, err)
		}
	}
}

// The meta node is read as a few properties, never as a node.
//
// [REQ-1178]
func TestTheMetaNodeIsReadAsItsProperties(t *testing.T) {
	f := NewFake(t, "", "")
	c := fakeClient(t, f)
	meta := map[string]any{"id": "m", "props": map[string]any{"praxium_id": "kg1", "kg": "kg1", "kg_version_id": "v1", "applied_seq": int64(42), "generation": int64(2), "schema_version": int64(1), "max_sensitivity": "open", "loaded_at": "2030-01-01T00:00:00Z", "copied_hash": "abc"}}
	if err := c.Query(context.Background(), "g", nodeSetQuery("`"+MetaLabel+"`"), map[string]any{"rows": []any{meta}}); err != nil {
		t.Fatal(err)
	}
	got, found, err := c.MetaRead(context.Background(), "g")
	if err != nil || !found {
		t.Fatal(found, err)
	}
	want := map[string]any{"kg": "kg1", "kg_version_id": "v1", "applied_seq": int64(42), "generation": int64(2), "schema_version": int64(1), "max_sensitivity": "open", "loaded_at": "2030-01-01T00:00:00Z", "copied_hash": "abc"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the meta is %#v", got)
	}
}

// An answer that is larger than a caller may be given is stopped, and the connection that carried it is not used again.
//
// [REQ-1182]
func TestAnAnswerLargerThanTheLimitIsStopped(t *testing.T) {
	f := NewFake(t, "", "")
	c := fakeClient(t, f)
	graphWithANode(t, f, c)
	big := strings.Repeat("x", 64<<10)
	f.SetReader(func(string, string, map[string]any) (FakeResult, string) {
		rows := make([][]any, 100)
		for i := range rows {
			rows[i] = []any{big}
		}
		return FakeResult{Columns: []string{"s"}, Rows: rows}, ""
	})
	_, err := c.ReadQuery(context.Background(), "g", "MATCH (n) RETURN n", nil, 10, 0)
	if kernel.CodeOf(err) != CodeTooLarge {
		t.Fatalf("a large answer is %v", err)
	}
}

// A parameter that has no literal is refused before anything is sent.
//
// [REQ-1181]
func TestAParameterWithoutALiteralIsRefusedBeforeItIsSent(t *testing.T) {
	f := NewFake(t, "", "")
	c := fakeClient(t, f)
	graphWithANode(t, f, c)
	before := len(f.Log())
	_, err := c.ReadQuery(context.Background(), "g", "RETURN $x", map[string]any{"x": math.NaN()}, 10, 0)
	if err == nil || len(f.Log()) != before {
		t.Fatalf("a NaN was sent or accepted: %v", err)
	}
}
