package falkorsink

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// What the Fake answers with, in the shape a FalkorDB answers (RESP2): the statistics of a query that returns nothing, the header, the rows
// and the statistics of one that does, the list of the indexes, the list of the graphs, the version.

// FakeStyle is what differs between the versions of the server: the words of the errors that are told in words, and the version it says it is.
// A client that reads those words works with one version only; the tests run the same scenes in every style (and in one whose words say nothing).
type FakeStyle struct {
	// Name says the style in a line of a failure.
	Name string
	// GraphMissing is the error reply to GRAPH.DELETE of a graph that is not there (with its ERR).
	GraphMissing string
	// IndexExists is the error reply to CREATE INDEX of an index that is there.
	IndexExists string
	// Product and ProductVersion are what INFO says of the server (redis_version or valkey_version); GraphVersion is the number of the
	// module of the graphs (4.22.6 is 42206).
	Product, ProductVersion string
	GraphVersion            int
}

var (
	// FakeC4 is the 4.x server, with the words its own tests hold.
	FakeC4 = FakeStyle{Name: "c4", GraphMissing: "ERR Invalid graph operation on empty key", IndexExists: "ERR Attribute 'praxium_id' is already indexed",
		Product: "redis", ProductVersion: "8.10.2", GraphVersion: 42206}
	// FakeRust6 is the 6.x server on Valkey. The words of its errors are not known here: these are made up to be unlike FakeC4's, on purpose,
	// so that a client that reads words fails in this style. They are not what a 6.x server says.
	FakeRust6 = FakeStyle{Name: "rust6", GraphMissing: "ERR no graph by this name", IndexExists: "ERR an index of this kind is on the label already",
		Product: "valkey", ProductVersion: "9.2.0", GraphVersion: 60201}
	// FakeSilent says nothing in its errors: the reply to each of them is a bare ERR.
	FakeSilent = FakeStyle{Name: "silent", GraphMissing: "ERR", IndexExists: "ERR", Product: "valkey", ProductVersion: "9.2.0", GraphVersion: 60201}
)

// The error replies of a server that fails in ways the Fake does not make by itself, for SetFault (see FaultOn).
const (
	FakeTimedOut = "ERR Query timed out"
	FakeLoading  = "LOADING Redis is loading the dataset in memory"
	FakeBusy     = "BUSY Redis is busy running a script"
	FakeRetry    = "ERR Max pending queries exceeded, retry later"
)

// FakeNoPerm is the reply of a user who may not run a command.
func FakeNoPerm(command string) string {
	return "NOPERM User praxium has no permissions to run the '" + strings.ToLower(command) + "' command"
}

// FaultOn is a fault for SetFault: the reply text to the command (its first word, in any case) and, for GRAPH.QUERY, when contains is not
// empty only to a query that holds it. Others are answered as usual.
func FaultOn(command, contains, text string) func(args []string) string {
	return func(args []string) string {
		if !strings.EqualFold(args[0], command) {
			return ""
		}
		if contains != "" && !(len(args) > 2 && strings.Contains(args[2], contains)) {
			return ""
		}
		return text
	}
}

var errIndexExists = errors.New("index exists")

func (s FakeStyle) errorText(err error) string {
	if errors.Is(err, errIndexExists) {
		return s.IndexExists
	}
	var raw rawError
	if errors.As(err, &raw) {
		return string(raw)
	}
	return "ERR " + err.Error()
}

// rawError is an error reply that is sent as it is, with its own first word.
type rawError string

func (e rawError) Error() string { return string(e) }

func (s FakeStyle) info() string {
	text := fmt.Sprintf("# Server\r\n%s_version:%s\r\nos:Linux\r\n", s.Product, s.ProductVersion)
	return fmt.Sprintf("$%d\r\n%s\r\n", len(text), text)
}

// moduleList is MODULE LIST: one entry, the module of the graphs.
func (s FakeStyle) moduleList() string {
	return rarr(rarr(rbulk("name"), rbulk("graph"), rbulk("ver"), rint(s.GraphVersion), rbulk("path"), rbulk("/fake/falkordb.so"), rbulk("args"), rarr()))
}

// ---- RESP: each value is written whole, an array is its elements in order.

func rbulk(text string) string { return fmt.Sprintf("$%d\r\n%s\r\n", len(text), text) }

func rint(n int) string { return ":" + strconv.Itoa(n) + "\r\n" }

func rarr(elements ...string) string {
	return fmt.Sprintf("*%d\r\n", len(elements)) + strings.Join(elements, "")
}

func rbulks(items ...string) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = rbulk(it)
	}
	return out
}

// ---- statistics

type fakeStats struct{ labels, nodesCreated, nodesDeleted, relsCreated, relsDeleted, props, indices int }

// lines are the statistics a server tells, only the ones that are not zero (and the two it always tells).
func (s fakeStats) lines() []string {
	var out []string
	add := func(n int, text string) {
		if n > 0 {
			out = append(out, fmt.Sprintf("%s: %d", text, n))
		}
	}
	add(s.labels, "Labels added")
	add(s.indices, "Indices created")
	add(s.nodesCreated, "Nodes created")
	add(s.nodesDeleted, "Nodes deleted")
	add(s.props, "Properties set")
	add(s.relsCreated, "Relationships created")
	add(s.relsDeleted, "Relationships deleted")
	return append(out, "Cached execution: 0", "Query internal execution time: 0.250000 milliseconds")
}

// reply is the answer to a query that returns nothing: one array, the statistics.
func (s fakeStats) reply() string { return rarr(rarr(rbulks(s.lines()...)...)) }

// queryReply is the answer to a query that returns rows: the header, the rows, the statistics.
func queryReply(header, rows string) string {
	return rarr(header, rows, rarr(rbulks((fakeStats{}).lines()...)...))
}

// ---- reads: the list of the indexes, and the reads the check of a server asks (the properties of a node, counts)

var (
	reCheckProps = regexp.MustCompile("^MATCH \\(n:`(\\w+)` \\{praxium_id: \\$id\\}\\) RETURN (n\\.`[A-Za-z_][A-Za-z0-9_.]*`(?:, n\\.`[A-Za-z_][A-Za-z0-9_.]*`)*)$")
	reCountNodes = regexp.MustCompile("^MATCH \\(n:`(\\w+)`\\) RETURN count\\(n\\)$")
	reCountRels  = regexp.MustCompile("^MATCH \\(a:`(\\w+)`\\)-\\[e:`(\\w+)`\\]->\\(b:`(\\w+)`\\) RETURN count\\(e\\)$")
)

// read answers the queries that read; ok is false for a query that is not one.
func (f *Fake) read(g *fakeGraph, params map[string]any, query string, compact bool) (string, bool, error) {
	if query == indexListQuery {
		return f.indexList(g), true, nil
	}
	if m := reCheckProps.FindStringSubmatch(query); m != nil {
		return f.propsReply(g, m, params, compact), true, nil
	}
	if m := reCountNodes.FindStringSubmatch(query); m != nil {
		n := 0
		for _, node := range g.nodes {
			if node.Label == m[1] || slices.Contains(node.Labels, m[1]) {
				n++
			}
		}
		return countReply(n, compact), true, nil
	}
	if m := reCountRels.FindStringSubmatch(query); m != nil {
		n := 0
		for _, r := range g.rels {
			if r.Type == m[2] && g.nodes[r.Src].Label == m[1] && g.nodes[r.Dst].Label == m[3] {
				n++
			}
		}
		return countReply(n, compact), true, nil
	}
	return "", false, nil
}

func (f *Fake) indexList(g *fakeGraph) string {
	type entry struct{ label, prop string }
	var entries []entry
	for l, props := range g.indexed {
		for p := range props {
			entries = append(entries, entry{l, p})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].label != entries[j].label {
			return entries[i].label < entries[j].label
		}
		return entries[i].prop < entries[j].prop
	})
	header := rarr(rbulks("label", "properties", "types", "options", "language", "stopwords", "entitytype", "status", "info")...)
	rows := make([]string, 0, len(entries))
	for _, e := range entries {
		types := rarr(rbulk(e.prop), rarr(rbulk("RANGE")))
		rows = append(rows, rarr(rbulk(e.label), rarr(rbulk(e.prop)), types, "*-1\r\n", rbulk(""), rarr(), rbulk("NODE"), rbulk("OPERATIONAL"), "*-1\r\n"))
	}
	return queryReply(header, rarr(rows...))
}

// countReply is the answer to a query that returns one number (RETURN count(...)): an integer, with its type in front in the compact form.
func countReply(n int, compact bool) string {
	if compact {
		return queryReply(rarr(rarr(rint(1), rbulk("count"))), rarr(rarr(rarr(rint(3), rint(n)))))
	}
	return queryReply(rarr(rbulk("count")), rarr(rarr(rint(n))))
}

// propsReply is the values of properties of one node, as a server types them: in the compact form each value is [type, value] with the type
// 1 null, 2 string, 3 integer, 4 boolean, 5 double, 6 array; in the other form integers are integers and the rest is text.
func (f *Fake) propsReply(g *fakeGraph, m []string, params map[string]any, compact bool) string {
	id, _ := params["id"].(string)
	node, there := g.nodes[id]
	if !there || node.Label != m[1] {
		return queryReply(rarr(), rarr())
	}
	var header, row []string
	for _, col := range strings.Split(m[2], ", ") {
		name := strings.Trim(strings.TrimPrefix(col, "n."), "`")
		v := node.Props[name]
		if compact {
			header = append(header, rarr(rint(1), rbulk("n."+name)))
			row = append(row, compactValue(v))
		} else {
			header = append(header, rbulk("n."+name))
			row = append(row, plainValue(v))
		}
	}
	return queryReply(rarr(header...), rarr(rarr(row...)))
}

func compactValue(v any) string {
	switch x := v.(type) {
	case string:
		return rarr(rint(2), rbulk(x))
	case int64:
		return rarr(rint(3), ":"+strconv.FormatInt(x, 10)+"\r\n")
	case bool:
		return rarr(rint(4), rbulk(strconv.FormatBool(x)))
	case float64:
		return rarr(rint(5), rbulk(strconv.FormatFloat(x, 'g', 15, 64)))
	case []any:
		elems := make([]string, len(x))
		for i, e := range x {
			elems[i] = compactValue(e)
		}
		return rarr(rint(6), rarr(elems...))
	}
	return rarr(rint(1), "$-1\r\n")
}

func plainValue(v any) string {
	switch x := v.(type) {
	case string:
		return rbulk(x)
	case int64:
		return ":" + strconv.FormatInt(x, 10) + "\r\n"
	case bool:
		return rbulk(strconv.FormatBool(x))
	case float64:
		return rbulk(strconv.FormatFloat(x, 'g', 15, 64))
	case []any:
		elems := make([]string, len(x))
		for i, e := range x {
			elems[i] = plainValue(e)
		}
		return rarr(elems...)
	}
	return "$-1\r\n"
}
