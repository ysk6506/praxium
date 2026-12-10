package falkorsink

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// The reads of a person's query (GRAPH.RO_QUERY) in the Fake: a query is answered by the function a test gave (SetReader), or, for the few reads
// of this unit (the meta node, the lists of names), by the Fake itself. The reply is written in the compact form, from values of Go.

// FakeResult is what a reader of the Fake answers: the names of the columns and the rows. A value is nil, a bool, an int, an int64, a float64, a
// string, a []any, a map[string]any, a FakeNodeValue or a FakeEdgeValue.
type FakeResult struct {
	Columns []string
	Rows    [][]any
}

// FakeNodeValue is a node as a value of a row: its labels and properties.
type FakeNodeValue struct {
	ID     int
	Labels []string
	Props  map[string]any
}

// FakeEdgeValue is a relationship as a value of a row.
type FakeEdgeValue struct {
	ID, Src, Dst int
	Type         string
	Props        map[string]any
}

// FakePoint is a point as a value of a row.
type FakePoint struct{ Lat, Lon float64 }

// SetReader gives the Fake the function that answers the queries of GRAPH.RO_QUERY it does not know itself; a text it returns is an error reply
// (with its ERR). Its arguments are the graph, the text of the query (without the parameters) and the parameters.
func (f *Fake) SetReader(fn func(graph, query string, params map[string]any) (FakeResult, string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reader = fn
}

// ROQueries is the texts of the GRAPH.RO_QUERY commands received (with their parameters, as they were sent).
func (f *Fake) ROQueries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, l := range f.log {
		if strings.HasPrefix(l, "GRAPH.RO_QUERY ") {
			out = append(out, l)
		}
	}
	return out
}

var reFirstNode = regexp.MustCompile("^MATCH \\(n:`(\\w+)`\\) RETURN n LIMIT 1$")

// names are the numbers a graph gives to labels, types of relationships and names of properties, in the order they are first used.
type fakeNames struct{ labels, rels, keys []string }

func idOf(list *[]string, name string) int {
	for i, n := range *list {
		if n == name {
			return i
		}
	}
	*list = append(*list, name)
	return len(*list) - 1
}

// roArgs reads the arguments of GRAPH.RO_QUERY after the query: TIMEOUT and its number, and --compact, in any order.
func roArgs(args []string) (compact bool, err error) {
	for i := 3; i < len(args); i++ {
		switch strings.ToUpper(args[i]) {
		case "--COMPACT":
			compact = true
		case "TIMEOUT":
			if i+1 >= len(args) {
				return false, rawError("ERR Failed to parse query timeout value")
			}
			if n, err := strconv.Atoi(args[i+1]); err != nil || n < 0 {
				return false, rawError("ERR Failed to parse query timeout value")
			}
			i++
		default:
			return false, rawError("ERR Unknown argument '" + args[i] + "'")
		}
	}
	return compact, nil
}

// roQuery answers GRAPH.RO_QUERY: the arguments after the query are TIMEOUT and its number, and --compact, in any order.
func (f *Fake) roQuery(args []string) (string, error) {
	if len(args) < 3 {
		return "", rawError("ERR wrong number of arguments for 'graph.ro_query' command")
	}
	compact, err := roArgs(args)
	if err != nil {
		return "", err
	}
	g := f.graphs[args[1]]
	if g == nil {
		return "", rawError(f.style.GraphMissing)
	}
	params, query, err := parseParams(args[2])
	if err != nil {
		return "", errors.New("Failed to parse the parameters: " + err.Error())
	}
	if !compact {
		return "", rawError("ERR the fake FalkorDB answers a read in the compact form only")
	}
	names := f.namesOf(args[1])
	if reply, ok := f.roKnown(g, query, names); ok {
		return reply, nil
	}
	if reply, ok, err := f.read(g, params, query, true); ok {
		return reply, err
	}
	if m := reFirstNode.FindStringSubmatch(query); m != nil {
		return f.resultReply(firstNodeOf(g, m[1]), names), nil
	}
	if f.reader == nil {
		return "", errors.New("the fake FalkorDB does not know this read: " + query)
	}
	res, text := f.reader(args[1], query, params)
	if text != "" {
		return "", errors.New(text)
	}
	return f.resultReply(res, names), nil
}

// roKnown answers the reads of the client itself: the names of the labels, relationship types and properties, and the meta node.
func (f *Fake) roKnown(g *fakeGraph, query string, names *fakeNames) (string, bool) {
	switch query {
	case "CALL db.labels()":
		return f.nameList(g, "label", names.labels), true
	case "CALL db.relationshipTypes()":
		return f.nameList(g, "relationshipType", names.rels), true
	case "CALL db.propertyKeys()":
		return f.nameList(g, "propertyKey", names.keys), true
	case metaQuery:
		return f.metaReply(g, names), true
	}
	return "", false
}

// firstNodeOf is the first node (by id) that has a label.
func firstNodeOf(g *fakeGraph, label string) FakeResult {
	res := FakeResult{Columns: []string{"n"}}
	ids := make([]string, 0, len(g.nodes))
	for id := range g.nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if n := g.nodes[id]; n.Label == label || slices.Contains(n.Labels, label) {
			res.Rows = [][]any{{FakeNodeValue{ID: 0, Labels: append([]string{n.Label}, n.Labels...), Props: n.Props}}}
			break
		}
	}
	return res
}

func (f *Fake) namesOf(graph string) *fakeNames {
	if f.tables == nil {
		f.tables = map[string]*fakeNames{}
	}
	if f.tables[graph] == nil {
		f.tables[graph] = &fakeNames{}
	}
	return f.tables[graph]
}

func (f *Fake) nameList(_ *fakeGraph, column string, list []string) string {
	rows := make([]string, len(list))
	for i, n := range list {
		rows[i] = rarr(rarr(rint(2), rbulk(n)))
	}
	return queryReply(rarr(rarr(rint(1), rbulk(column))), rarr(rows...))
}

func (f *Fake) metaReply(g *fakeGraph, names *fakeNames) string {
	var meta map[string]any
	for _, n := range g.nodes {
		if n.Label == MetaLabel {
			meta = n.Props
		}
	}
	cols := []string{"m.kg", "m.kg_version_id", "m.applied_seq", "m.generation", "m.schema_version", "m.max_sensitivity", "m.loaded_at", "m.copied_hash"}
	res := FakeResult{Columns: cols}
	if meta != nil {
		row := make([]any, len(cols))
		for i, c := range cols {
			row[i] = meta[strings.TrimPrefix(c, "m.")]
		}
		res.Rows = [][]any{row}
	}
	return f.resultReply(res, names)
}

func (f *Fake) resultReply(res FakeResult, names *fakeNames) string {
	header := make([]string, len(res.Columns))
	for i, c := range res.Columns {
		header[i] = rarr(rint(1), rbulk(c))
	}
	rows := make([]string, len(res.Rows))
	for i, r := range res.Rows {
		cells := make([]string, len(r))
		for j, v := range r {
			cells[j] = fakeCell(v, names)
		}
		rows[i] = rarr(cells...)
	}
	return queryReply(rarr(header...), rarr(rows...))
}

func fakeCell(v any, names *fakeNames) string {
	pair := func(t int, value string) string { return rarr(rint(t), value) }
	switch x := v.(type) {
	case nil:
		return rarr(rint(1), "$-1\r\n")
	case string:
		return pair(2, rbulk(x))
	case int:
		return pair(3, rint(x))
	case int64:
		return pair(3, rint(int(x)))
	case bool:
		return pair(4, rbulk(strconv.FormatBool(x)))
	case float64:
		return pair(5, rbulk(fakeDouble(x)))
	case []any:
		items := make([]string, len(x))
		for i, e := range x {
			items[i] = fakeCell(e, names)
		}
		return pair(6, rarr(items...))
	case map[string]any:
		return pair(10, fakeMap(x, names))
	}
	return fakeEntity(v, names, pair)
}

// fakeDouble is the text of a double: the infinities and NaN the way the server says them.
func fakeDouble(x float64) string {
	switch {
	case math.IsInf(x, 1):
		return "inf"
	case math.IsInf(x, -1):
		return "-inf"
	case math.IsNaN(x):
		return "nan"
	}
	return strconv.FormatFloat(x, 'g', -1, 64)
}

func fakeMap(x map[string]any, names *fakeNames) string {
	keys := make([]string, 0, len(x))
	for k := range x {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var items []string
	for _, k := range keys {
		items = append(items, rbulk(k), fakeCell(x[k], names))
	}
	return rarr(items...)
}

// fakeEntity writes a point, a node or a relationship.
func fakeEntity(v any, names *fakeNames, pair func(int, string) string) string {
	switch x := v.(type) {
	case FakePoint:
		return pair(11, rarr(rbulk(strconv.FormatFloat(x.Lat, 'f', -1, 64)), rbulk(strconv.FormatFloat(x.Lon, 'f', -1, 64))))
	case FakeNodeValue:
		labels := make([]string, len(x.Labels))
		for i, l := range x.Labels {
			labels[i] = rint(idOf(&names.labels, l))
		}
		return pair(8, rarr(rint(x.ID), rarr(labels...), fakeProps(x.Props, names)))
	case FakeEdgeValue:
		return pair(7, rarr(rint(x.ID), rint(idOf(&names.rels, x.Type)), rint(x.Src), rint(x.Dst), fakeProps(x.Props, names)))
	}
	panic(fmt.Sprintf("the fake FalkorDB cannot write a value of %T", v))
}

// fakeProps writes the properties of a node: [[key number, type, value], ...], the value without its type in front of it.
func fakeProps(props map[string]any, names *fakeNames) string {
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	items := make([]string, 0, len(keys))
	for _, k := range keys {
		cell := fakeCell(props[k], names) // [type, value]: the same bytes after "*2\r\n"
		items = append(items, "*3\r\n"+rint(idOf(&names.keys, k))+strings.TrimPrefix(cell, "*2\r\n"))
	}
	return rarr(items...)
}
