package falkorsink

import (
	"context"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What goes into the text of a query is a name of the model (a type, a link type), checked and in backticks. Everything that comes from the
// KG (an id, a value) goes through a parameter: the server reads it as a literal of Cypher, escaped here, and never as part of the query.
var (
	labelName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,127}$`)
	propName  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]{0,127}$`)
	paramName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
)

// quoteName is name in backticks, or an error when it is not a name of the model.
func quoteName(name string) (string, error) {
	if !labelName.MatchString(name) {
		return "", kernel.Errorf(CodeModel, "%q is not a name this export can write as a label or a relationship type", name)
	}
	return "`" + name + "`", nil
}

// Query runs a Cypher query on a graph with its parameters (GRAPH.QUERY graph "CYPHER name=literal ... query").
func (c *Client) Query(ctx context.Context, graph, query string, params map[string]any) error {
	text, err := withParams(query, params)
	if err != nil {
		return err
	}
	_, err = c.Do(ctx, "GRAPH.QUERY", graph, text)
	return err
}

// Graphs is the names of the graphs the server has (GRAPH.LIST).
func (c *Client) Graphs(ctx context.Context) ([]string, error) {
	reply, err := c.Do(ctx, "GRAPH.LIST")
	if err != nil {
		return nil, err
	}
	list, ok := reply.([]any)
	if reply != nil && !ok {
		return nil, kernel.Errorf(CodeProtocol, "FalkorDB at %s answered GRAPH.LIST with something that is not a list", c.cfg.Addr)
	}
	names := make([]string, 0, len(list))
	for _, e := range list {
		s, ok := e.(string)
		if !ok {
			return nil, kernel.Errorf(CodeProtocol, "FalkorDB at %s answered GRAPH.LIST with a name that is not a string", c.cfg.Addr)
		}
		names = append(names, s)
	}
	return names, nil
}

func (c *Client) hasGraph(ctx context.Context, graph string) (bool, error) {
	names, err := c.Graphs(ctx)
	return slices.Contains(names, graph), err
}

// DeleteGraph deletes the graph; a graph that is not there is not an error. Whether it is there is asked of the list of the graphs and
// never read out of the words of an error, which differ from one version of the server to the next. A delete that fails is asked about
// once more, for another client may have deleted the graph between the look and the delete.
func (c *Client) DeleteGraph(ctx context.Context, graph string) error {
	there, err := c.hasGraph(ctx, graph)
	if err != nil || !there {
		return err
	}
	_, err = c.Do(ctx, "GRAPH.DELETE", graph)
	if err == nil {
		return nil
	}
	if still, lerr := c.hasGraph(ctx, graph); lerr == nil && !still {
		return nil
	}
	return err
}

// NodeIndexes is the indexes of the nodes the server keeps (CALL db.indexes()): the properties that have one, for each label; never from the
// words of an error. known is false when the list has a shape this client does not read, so that the caller does not take "no index" from a
// list it could not read.
func (c *Client) NodeIndexes(ctx context.Context, graph string) (indexes map[string]map[string]bool, known bool, err error) {
	reply, err := c.Do(ctx, "GRAPH.QUERY", graph, indexListQuery)
	if err != nil {
		return nil, false, err
	}
	indexes, known = indexedProps(reply)
	return indexes, known, nil
}

// indexedProps reads the answer of CALL db.indexes(): [header, rows, statistics], the header the names of the columns. The columns that
// are used are label, properties and, when there is one, entitytype; others are passed over.
func indexedProps(reply any) (map[string]map[string]bool, bool) {
	parts, _ := reply.([]any)
	if len(parts) < 2 {
		return nil, false
	}
	header, _ := parts[0].([]any)
	rows, ok := parts[1].([]any)
	if !ok {
		return nil, false
	}
	col := columnsOf(header)
	li, lok := col["label"]
	pi, pok := col["properties"]
	if !lok || !pok {
		return nil, false
	}
	ei, eok := col["entitytype"]
	out := map[string]map[string]bool{}
	for _, r := range rows {
		row, _ := r.([]any)
		if li >= len(row) || pi >= len(row) {
			return nil, false
		}
		if eok && ei < len(row) && !isNodeIndex(row[ei]) {
			continue
		}
		label, _ := row[li].(string)
		props, _ := row[pi].([]any)
		addIndexed(out, label, props)
	}
	return out, true
}

// columnsOf is the place of each column of a header by its lowercase name.
func columnsOf(header []any) map[string]int {
	col := map[string]int{}
	for i, h := range header {
		if name, ok := h.(string); ok {
			col[strings.ToLower(name)] = i
		}
	}
	return col
}

// isNodeIndex is false for an index of relationships: its column says an entity type other than NODE (an empty one is a node).
func isNodeIndex(entityType any) bool {
	kind, _ := entityType.(string)
	return kind == "" || strings.EqualFold(kind, "NODE")
}

func addIndexed(out map[string]map[string]bool, label string, props []any) {
	for _, p := range props {
		if name, ok := p.(string); ok {
			if out[label] == nil {
				out[label] = map[string]bool{}
			}
			out[label][name] = true
		}
	}
}

func withParams(query string, params map[string]any) (string, error) {
	if len(params) == 0 {
		return query, nil
	}
	names := make([]string, 0, len(params))
	for n := range params {
		if !paramName.MatchString(n) {
			return "", kernel.Errorf(CodeConfig, "%q is not a name of a parameter", n)
		}
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("CYPHER")
	for _, n := range names {
		b.WriteString(" " + n + "=")
		if err := writeLiteral(&b, params[n]); err != nil {
			return "", err
		}
	}
	b.WriteString(" " + query)
	return b.String(), nil
}

// writeLiteral writes a value as a literal of Cypher: null, true, false, a number, a string in double quotes with the escapes of
// Cypher, a list, or a map whose keys are in backticks.
func writeLiteral(b *strings.Builder, v any) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case int:
		b.WriteString(strconv.Itoa(x))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case float64:
		return writeFloat(b, x)
	case string:
		writeString(b, x)
	case []any:
		return writeList(b, x)
	case []map[string]any:
		list := make([]any, len(x))
		for i, e := range x {
			list[i] = e
		}
		return writeList(b, list)
	case map[string]any:
		return writeMap(b, x)
	default:
		return kernel.Errorf(CodeConfig, "a value of the type %T has no literal of Cypher", v)
	}
	return nil
}

func writeFloat(b *strings.Builder, x float64) error {
	text, err := floatLiteral(x)
	b.WriteString(text)
	return err
}

// floatLiteral is a float as a literal of Cypher that the server reads as a float and never as an integer: the digits always have a point
// (2.0, not 2: a literal without one is an integer, and an integer past 64 bits is an error). The shortest digits that read back the same
// number are used. A number of 1e21 and more, or under 1e-6, is written with an exponent (1.0e21, 1.5e-7: a point in the digits, no plus
// sign), so that a number of 300 digits does not go into the query. A number that is not finite (NaN, an infinity) has no literal in a
// parameter and is an error here; the shape of a property never gives one (it keeps such a text as text).
func floatLiteral(x float64) (string, error) {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return "", kernel.Errorf(CodeConfig, "a number that is not finite has no literal of Cypher")
	}
	switch abs := math.Abs(x); {
	case abs == 0:
		if math.Signbit(x) {
			return "-0.0", nil
		}
		return "0.0", nil
	case abs >= 1e21 || abs < 1e-6:
		mantissa, exp, _ := strings.Cut(strconv.FormatFloat(x, 'e', -1, 64), "e")
		if !strings.Contains(mantissa, ".") {
			mantissa += ".0"
		}
		n, _ := strconv.Atoi(exp)
		return mantissa + "e" + strconv.Itoa(n), nil
	}
	text := strconv.FormatFloat(x, 'f', -1, 64)
	if !strings.Contains(text, ".") {
		text += ".0"
	}
	return text, nil
}

func writeList(b *strings.Builder, list []any) error {
	b.WriteByte('[')
	for i, e := range list {
		if i > 0 {
			b.WriteByte(',')
		}
		if err := writeLiteral(b, e); err != nil {
			return err
		}
	}
	b.WriteByte(']')
	return nil
}

func writeMap(b *strings.Builder, m map[string]any) error {
	keys := make([]string, 0, len(m))
	for k := range m {
		if !propName.MatchString(k) {
			return kernel.Errorf(CodeConfig, "%q is not a name of a property this export can write", k)
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("`" + k + "`:")
		if err := writeLiteral(b, m[k]); err != nil {
			return err
		}
	}
	b.WriteByte('}')
	return nil
}

func writeString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range strings.ToValidUTF8(s, "�") {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == 0:
			// a NUL ends a string of the server, so it is left out
		case r < 0x20 || r == 0x7f:
			b.WriteString(`\u00` + strconv.FormatInt(int64(r)+0x100, 16)[1:])
		default:
			var buf [utf8.UTFMax]byte
			n := utf8.EncodeRune(buf[:], r)
			b.Write(buf[:n])
		}
	}
	b.WriteByte('"')
}
