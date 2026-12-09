package falkorsink

import (
	"context"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of the compatibility of the export with the versions of FalkorDB (ADR-0207): what is written is the same for every version, and
// nothing is read out of the words of an error.

func fakeClient(t *testing.T, f *Fake) *Client {
	t.Helper()
	c, err := Dial(context.Background(), Config{Addr: f.Addr(), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// A float is written with a point or an exponent, so that the server reads a float and never an integer; the shortest digits that read back
// the same number are used; an exponent has no plus sign; a number that is not finite has no literal.
//
// [REQ-461]
func TestAFloatIsWrittenAsAFloatAndNeverAsAnInteger(t *testing.T) {
	cases := map[float64]string{
		2: "2.0", -3: "-3.0", 0: "0.0", 2.5: "2.5", 0.1: "0.1", 100: "100.0", 1e20: "100000000000000000000.0", 123456789.125: "123456789.125",
		1e21: "1.0e21", 1.5e21: "1.5e21", -2e30: "-2.0e30", 1.5e-7: "1.5e-7", 1e-6: "0.000001", 5e-324: "5.0e-324",
		math.MaxFloat64: "1.7976931348623157e308", math.MaxInt64: "9223372036854776000.0",
	}
	for x, want := range cases {
		got, err := floatLiteral(x)
		if err != nil || got != want {
			t.Errorf("%v is written %q (%v), want %q", x, got, err, want)
		}
		if !strings.ContainsAny(got, ".e") || strings.Contains(got, "+") {
			t.Errorf("%q is not a literal of a float without a plus", got)
		}
		if n, err := literalNumber(got); err != nil || n != x {
			t.Errorf("%q reads back as %v (%v), not %v as a float", got, n, err, x)
		}
	}
	if got, _ := floatLiteral(math.Copysign(0, -1)); got != "-0.0" {
		t.Errorf("minus zero is %q", got)
	}
	for _, x := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		var b strings.Builder
		if err := writeLiteral(&b, x); kernel.CodeOf(err) != CodeConfig {
			t.Errorf("%v has a literal: %q %v", x, b.String(), err)
		}
	}
	var b strings.Builder
	if err := writeLiteral(&b, []any{int64(math.MinInt64), int64(math.MaxInt64), int64(2), float64(2)}); err != nil || b.String() != "[-9223372036854775808,9223372036854775807,2,2.0]" {
		t.Errorf("an integer stays an integer and a float stays a float: %q %v", b.String(), err)
	}
}

// The Fake reads the literals as a server does: 2 is an integer and 2.0 a float, an integer that does not fit in 64 bits, a plus in an
// exponent, NaN and an infinity are errors, so a writer that is wrong shows in a test.
//
// [REQ-461]
func TestTheFakeTellsAnIntegerFromAFloatAndRefusesWhatAServerRefuses(t *testing.T) {
	f := NewFake(t, "", "")
	c := fakeClient(t, f)
	row := map[string]any{"id": "n1", "props": map[string]any{"praxium_id": "n1", "f": float64(2), "i": int64(2), "big": 1e21, "tiny": 1.5e-7}}
	if err := c.Query(context.Background(), "g", nodeSetQuery("`A`"), map[string]any{"rows": []any{row}}); err != nil {
		t.Fatal(err)
	}
	p := f.Nodes("g")["n1"].Props
	if p["f"] != float64(2) || p["i"] != int64(2) || p["big"] != 1e21 || p["tiny"] != 1.5e-7 {
		t.Fatalf("the types are %#v", p)
	}
	for _, lit := range []string{"99999999999999999999", "1e+21", "NaN", "Infinity", "-inf", "1e999", ".5", "2.", "0x10"} {
		err := c.Query(context.Background(), "g", nodeSetQuery("`A`"), nil) // a query with no rows is fine
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Do(context.Background(), "GRAPH.QUERY", "g", "CYPHER rows=[{`id`:"+lit+"}] "+nodeSetQuery("`A`")); err == nil {
			t.Errorf("the fake took %s as a literal", lit)
		}
	}
}

// A write that returns nothing answers the statistics, in one array, as a server does; a read answers the header, the rows and the statistics.
//
// [REQ-461]
func TestAWriteAnswersTheStatisticsAndAReadAnswersThreeParts(t *testing.T) {
	f := NewFake(t, "", "")
	c := fakeClient(t, f)
	row := map[string]any{"id": "n1", "props": map[string]any{"praxium_id": "n1", "a": "x"}}
	text, _ := withParams(nodeSetQuery("`A`"), map[string]any{"rows": []any{row}})
	reply, err := c.Do(context.Background(), "GRAPH.QUERY", "g", text)
	if err != nil {
		t.Fatal(err)
	}
	parts, ok := reply.([]any)
	if !ok || len(parts) != 1 {
		t.Fatalf("a write answers one array: %#v", reply)
	}
	stats, _ := parts[0].([]any)
	got := fmtAll(stats)
	for _, want := range []string{"Labels added: 1", "Nodes created: 1", "Properties set: 2", "Cached execution: 0"} {
		if !strings.Contains(got, want) {
			t.Errorf("the statistics lack %q: %s", want, got)
		}
	}
	if _, _, err := c.NodeIndexes(context.Background(), "g"); err != nil {
		t.Fatal(err)
	}
	list, err := c.Do(context.Background(), "GRAPH.QUERY", "g", indexListQuery)
	if parts, _ := list.([]any); err != nil || len(parts) != 3 {
		t.Fatalf("a read answers three parts: %#v %v", list, err)
	}
}

func fmtAll(list []any) string {
	var b strings.Builder
	for _, e := range list {
		b.WriteString(e.(string) + "\n")
	}
	return b.String()
}

// Whether a graph is there is asked of the list of the graphs: deleting a graph that is not there is no error in any wording of the server,
// and deleting one that is there deletes it.
//
// [REQ-461]
func TestDeletingAGraphThatIsNotThereDoesNotDependOnTheWordsOfTheServer(t *testing.T) {
	for _, style := range []FakeStyle{FakeC4, FakeRust6, FakeSilent, {Name: "empty", GraphMissing: "", Product: "redis"}} {
		f := NewFake(t, "", "")
		f.SetStyle(style)
		c := fakeClient(t, f)
		ctx := context.Background()
		if err := c.DeleteGraph(ctx, "nope"); err != nil {
			t.Errorf("%s: a graph that is not there: %v", style.Name, err)
		}
		if got := strings.Join(f.Log(), "\n"); strings.Contains(got, "GRAPH.DELETE") {
			t.Errorf("%s: a graph that is not there was asked to be deleted:\n%s", style.Name, got)
		}
		if err := c.Query(ctx, "there", indexQuery("`A`", "praxium_id"), nil); err != nil {
			t.Fatal(err)
		}
		if err := c.DeleteGraph(ctx, "there"); err != nil || len(f.Graphs()) != 0 {
			t.Errorf("%s: a graph that is there: %v %v", style.Name, err, f.Graphs())
		}
	}
}

// A refusal of the delete of a graph that is there is an error, with the code and the words of the server; so is a list that is refused.
//
// [REQ-461]
func TestARefusedDeleteOrListIsAnErrorOfTheServer(t *testing.T) {
	f := NewFake(t, "", "")
	c := fakeClient(t, f)
	ctx := context.Background()
	if err := c.Query(ctx, "there", indexQuery("`A`", "praxium_id"), nil); err != nil {
		t.Fatal(err)
	}
	f.SetFault(FaultOn("GRAPH.DELETE", "", FakeNoPerm("GRAPH.DELETE")))
	if err := c.DeleteGraph(ctx, "there"); kernel.CodeOf(err) != CodeQuery || !strings.Contains(err.Error(), "NOPERM") {
		t.Fatalf("a delete that is refused: %v", err)
	}
	f.SetFault(FaultOn("GRAPH.LIST", "", FakeNoPerm("GRAPH.LIST")))
	if err := c.DeleteGraph(ctx, "there"); kernel.CodeOf(err) != CodeQuery {
		t.Fatalf("a list that is refused: %v", err)
	}
	if err := Test(ctx, Config{Addr: f.Addr()}); kernel.CodeOf(err) != CodeQuery {
		t.Fatalf("the test of a connection says the list is refused: %v", err)
	}
}

// The list of the indexes is read by the names of its columns: an index of a relationship is not an index of the nodes of a label, and a list in
// a shape that is not read says so (known false) instead of saying "no index".
//
// [REQ-461]
func TestTheListOfTheIndexesIsReadByTheNamesOfItsColumns(t *testing.T) {
	header := []any{"label", "properties", "types", "entitytype", "status"}
	row := func(label string, props []any, kind string) any { return []any{label, props, nil, kind, "OPERATIONAL"} }
	reply := []any{header, []any{
		row("A", []any{"praxium_id"}, "NODE"), row("B", []any{"name"}, "NODE"), row("C", []any{"name", "praxium_id"}, "NODE"), row("R", []any{"praxium_id"}, "RELATIONSHIP"),
	}, []any{}}
	got, known := indexedProps(reply)
	want := map[string]map[string]bool{"A": {"praxium_id": true}, "B": {"name": true}, "C": {"name": true, "praxium_id": true}}
	if !known || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v %v", got, known)
	}
	for name, bad := range map[string]any{"not a list": "x", "no rows": []any{header}, "no columns": []any{[]any{"a", "b"}, []any{}}, "short row": []any{header, []any{[]any{"A"}}}, "nil": nil} {
		if _, known := indexedProps(bad); known {
			t.Errorf("%s: read as known", name)
		}
	}
	if got, known := indexedProps([]any{header, []any{}, []any{}}); !known || len(got) != 0 {
		t.Errorf("a list with no index: %v %v", got, known)
	}
}

type stubRunner struct{ queries []string }

func (s *stubRunner) Query(_ context.Context, _, q string, p map[string]any) error {
	rows, _ := p["rows"].([]any)
	s.queries = append(s.queries, q+" #"+strconv.Itoa(len(rows)))
	return nil
}
func (s *stubRunner) MetaRead(context.Context, string) (map[string]any, bool, error) {
	return nil, false, nil
}
func (s *stubRunner) DeleteGraph(context.Context, string) error { return nil }
func (s *stubRunner) NodeIndexes(context.Context, string) (map[string]map[string]bool, bool, error) {
	return nil, true, nil
}
func (s *stubRunner) Close() error { return nil }

// The same id twice in the rows of one query is one row, the later one: servers do not agree on what a MERGE does with the same key twice in
// one batch, so the export never sends that. The same id in two queries (two labels) is two rows.
//
// [REQ-463]
func TestTheSameIdTwiceInOneBatchIsSentOnceAndTheLaterRowWins(t *testing.T) {
	s := &stubRunner{}
	x := &pass{cli: s, size: 3, bufs: map[string]*buffer{}}
	ctx := context.Background()
	var n, other int64
	for _, row := range []map[string]any{{"id": "a", "v": 1}, {"id": "b", "v": 1}, {"id": "a", "v": 2}} {
		if err := x.add(ctx, "Q", row, &n); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.queries) != 0 || len(x.bufs["Q"].rows) != 2 {
		t.Fatalf("the batch is not full with two ids: %v %d", s.queries, len(x.bufs["Q"].rows))
	}
	if got := x.bufs["Q"].rows[0].(map[string]any)["v"]; got != 2 {
		t.Fatalf("the later row wins: %v", got)
	}
	_ = x.add(ctx, "R", map[string]any{"id": "a"}, &other)
	_ = x.add(ctx, "Q", map[string]any{"id": "c"}, &n)
	if len(s.queries) != 1 || s.queries[0] != "Q #3" || n != 3 || len(x.bufs["R"].rows) != 1 {
		t.Fatalf("a full batch is sent and the ids start again: %v %d", s.queries, n)
	}
	_ = x.add(ctx, "Q", map[string]any{"id": "a"}, &n) // the id of the batch that went is new in the next one
	if len(x.bufs["Q"].rows) != 1 {
		t.Fatalf("%d rows", len(x.bufs["Q"].rows))
	}
}

// A list is a list of a property only when it is of one kind (strings, booleans or integers); a mixed list is JSON text, as a map is. A decimal
// text beyond 64 bits is a float, which is written so that a server reads it.
//
// [REQ-462]
func TestListsOfOneKindStayListsAndNumbersBeyond64BitsAreFloats(t *testing.T) {
	for in, want := range map[string]any{
		"strings": []any{"a", "b"}, "ints": []any{int64(1), int64(2)}, "bools": []any{true, false}, "empty": []any{},
		"mixed": `[1,"a"]`, "int and bool": `[1,true]`, "nil in": `[null]`, "float in": `[1.5]`, "nested": `[[1]]`,
	} {
		list := map[string][]any{"strings": {"a", "b"}, "ints": {int64(1), int64(2)}, "bools": {true, false}, "empty": {},
			"mixed": {int64(1), "a"}, "int and bool": {int64(1), true}, "nil in": {nil}, "float in": {1.5}, "nested": {[]any{int64(1)}}}[in]
		if got := scalar(list); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %#v, want %#v", in, got, want)
		}
	}
	n, ok := number("99999999999999999999")
	if f, isFloat := n.(float64); !ok || !isFloat || f != 1e20 {
		t.Fatalf("beyond 64 bits: %#v", n)
	}
	var b strings.Builder
	if err := writeLiteral(&b, n); err != nil || b.String() != "100000000000000000000.0" {
		t.Fatalf("written %q %v", b.String(), err)
	}
	if n, ok := number("9223372036854775807"); !ok || n != int64(math.MaxInt64) {
		t.Fatalf("the largest integer stays one: %#v", n)
	}
	if _, ok := number("NaN"); ok {
		t.Fatal("NaN is a number")
	}
}
