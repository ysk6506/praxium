package falkorsink

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What a read of a person's query may take of memory: the reply is read whole, so a query that answers more than this is stopped and the caller is
// told to narrow it (LIMIT).
const (
	maxReadBytes = 4 << 20
	maxReadDepth = 24
)

// ReadResult is what a read query answered: the names of the columns, the rows as values of JSON, and whether the rows were cut at the limit.
type ReadResult struct {
	Columns   []string
	Rows      [][]any
	Truncated bool
}

// ReadQuery runs a query that only reads (GRAPH.RO_QUERY graph "CYPHER name=literal ... query" TIMEOUT ms --compact): the server refuses a query
// that writes, and stops one that runs longer than the timeout. Rows past maxRows are dropped. Values are of JSON: numbers, text, booleans, nil, lists
// and maps; a node, a relationship, a path and a point are maps with a "_type".
func (c *Client) ReadQuery(ctx context.Context, graph, query string, params map[string]any, maxRows int, timeout time.Duration) (ReadResult, error) {
	text, err := withParams(query, params)
	if err != nil {
		return ReadResult{}, kernel.Errorf(CodeConfig, "a parameter of the query cannot be sent: %v", err)
	}
	args := []string{"GRAPH.RO_QUERY", graph, text}
	if timeout > 0 {
		args = append(args, "TIMEOUT", strconv.FormatInt(timeout.Milliseconds(), 10))
	}
	args = append(args, "--compact")
	reply, err := c.do(ctx, budget{left: maxReadBytes, depth: maxReadDepth}, args...)
	if err != nil {
		return ReadResult{}, err
	}
	names := &nameTables{c: c, ctx: ctx, graph: graph}
	res, err := decodeRead(reply, maxRows, names)
	if err != nil {
		return ReadResult{}, kernel.Errorf(CodeProtocol, "FalkorDB at %s answered a query in a form this client does not read: %v", c.cfg.Addr, err)
	}
	return res, nil
}

// MetaRead is the properties of the meta node (see MetaLabel) of a graph, or found false when the graph is not there or has none. The existence
// of the graph comes from the list of graphs, never from the words of an error.
func (c *Client) MetaRead(ctx context.Context, graph string) (props map[string]any, found bool, err error) {
	there, err := c.hasGraph(ctx, graph)
	if err != nil || !there {
		return nil, false, err
	}
	res, err := c.ReadQuery(ctx, graph, metaQuery, nil, 2, 0)
	if err != nil {
		return nil, false, err
	}
	if len(res.Rows) == 0 {
		return nil, false, nil
	}
	props = map[string]any{}
	for i, col := range res.Columns {
		if i < len(res.Rows[0]) {
			props[strings.TrimPrefix(col, "m.")] = res.Rows[0][i]
		}
	}
	return props, true, nil
}

// metaQuery reads the properties of the meta node one by one, so that no node (and no internal id) is decoded for it.
var metaQuery = "MATCH (m:`" + MetaLabel + "`) RETURN m.kg, m.kg_version_id, m.applied_seq, m.generation, m.schema_version, m.max_sensitivity, m.loaded_at, m.copied_hash"

// nameTables turns the numbers a node or a relationship comes with (of its labels, its type and its property names) into names, from the lists the
// server keeps (CALL db.labels(), db.relationshipTypes(), db.propertyKeys()); a list is asked for when the first value needs it.
type nameTables struct {
	c                *Client
	ctx              context.Context
	graph            string
	labels, rels, pk []string
	have             [3]bool
}

func (n *nameTables) table(which int, query string) []string {
	cached := [][]string{n.labels, n.rels, n.pk}
	if n.have[which] {
		return cached[which]
	}
	n.have[which] = true
	var out []string
	if reply, err := n.c.do(n.ctx, budget{left: maxReadBytes, depth: maxReadDepth}, "GRAPH.RO_QUERY", n.graph, query, "--compact"); err == nil {
		if parts, _ := reply.([]any); len(parts) >= 2 {
			rows, _ := parts[1].([]any)
			for _, r := range rows {
				row, _ := r.([]any)
				name := ""
				if len(row) > 0 {
					if cell, _ := row[0].([]any); len(cell) == 2 {
						name, _ = cell[1].(string)
					}
				}
				out = append(out, name)
			}
		}
	}
	switch which {
	case 0:
		n.labels = out
	case 1:
		n.rels = out
	default:
		n.pk = out
	}
	return out
}

func nameAt(list []string, id int64, kind string) string {
	if id >= 0 && int(id) < len(list) && list[id] != "" {
		return list[id]
	}
	return fmt.Sprintf("%s#%d", kind, id)
}

func (n *nameTables) label(id int64) string {
	return nameAt(n.table(0, "CALL db.labels()"), id, "label")
}

func (n *nameTables) relType(id int64) string {
	return nameAt(n.table(1, "CALL db.relationshipTypes()"), id, "type")
}

func (n *nameTables) key(id int64) string {
	return nameAt(n.table(2, "CALL db.propertyKeys()"), id, "key")
}

// decodeRead reads a reply of a query in the compact form: [header, rows, statistics], the header [[kind, name], ...] and each value of a row
// [type, value]. A reply of one part is a query that returned nothing.
func decodeRead(reply any, maxRows int, names *nameTables) (ReadResult, error) {
	parts, ok := reply.([]any)
	if !ok {
		return ReadResult{}, fmt.Errorf("the answer is not a list")
	}
	if len(parts) < 2 {
		return ReadResult{Columns: []string{}, Rows: [][]any{}}, nil
	}
	cols, err := decodeHeader(parts[0])
	if err != nil {
		return ReadResult{}, err
	}
	res := ReadResult{Columns: cols, Rows: [][]any{}}
	rows, ok := parts[1].([]any)
	if !ok {
		return ReadResult{}, fmt.Errorf("the rows are not a list")
	}
	for i, r := range rows {
		if maxRows > 0 && i >= maxRows {
			res.Truncated = true
			break
		}
		out, err := decodeRow(r, names)
		if err != nil {
			return ReadResult{}, err
		}
		res.Rows = append(res.Rows, out)
	}
	return res, nil
}

func decodeHeader(raw any) ([]string, error) {
	header, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("the header is not a list")
	}
	cols := make([]string, 0, len(header))
	for _, h := range header {
		switch x := h.(type) {
		case []any:
			name := ""
			if len(x) >= 2 {
				name, _ = x[1].(string)
			}
			cols = append(cols, name)
		case string:
			cols = append(cols, x)
		default:
			return nil, fmt.Errorf("a column of the header is not a name")
		}
	}
	return cols, nil
}

func decodeRow(raw any, names *nameTables) ([]any, error) {
	row, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("a row is not a list")
	}
	out := make([]any, len(row))
	for j, cell := range row {
		v, err := decodeCell(cell, names, 0)
		if err != nil {
			return nil, err
		}
		out[j] = v
	}
	return out, nil
}

// The types of a value in the compact form.
const (
	vNull = 1 + iota
	vString
	vInteger
	vBoolean
	vDouble
	vArray
	vEdge
	vNode
	vPath
	vMap
	vPoint
)

func decodeCell(cell any, names *nameTables, depth int) (any, error) {
	pair, ok := cell.([]any)
	if !ok || len(pair) != 2 {
		return nil, fmt.Errorf("a value is not a [type, value] pair")
	}
	kind, ok := pair[0].(int64)
	if !ok {
		return nil, fmt.Errorf("the type of a value is not a number")
	}
	return decodeValue(kind, pair[1], names, depth+1)
}

type decoder func(raw any, names *nameTables, depth int) (any, error)

// decoderOf is how a value of a type is read; nil is a type of a newer server.
func decoderOf(kind int64) decoder {
	switch kind {
	case vNull:
		return func(any, *nameTables, int) (any, error) { return nil, nil }
	case vString:
		return decodeString
	case vInteger:
		return decodeInteger
	case vBoolean:
		return func(raw any, _ *nameTables, _ int) (any, error) { s, _ := raw.(string); return s == "true", nil }
	case vDouble:
		return decodeDouble
	case vArray:
		return decodeArray
	case vMap:
		return decodeMap
	case vNode:
		return decodeNode
	case vEdge:
		return decodeEdge
	case vPath:
		return decodePath
	case vPoint:
		return decodePoint
	}
	return nil
}

func decodeValue(kind int64, raw any, names *nameTables, depth int) (any, error) {
	if depth > 16 {
		return nil, fmt.Errorf("a value is nested too deep")
	}
	if dec := decoderOf(kind); dec != nil {
		return dec(raw, names, depth)
	}
	return map[string]any{"_type": "unsupported", "code": kind}, nil // a type of a newer server: said, not guessed
}

func decodeString(raw any, _ *nameTables, _ int) (any, error) {
	s, ok := raw.(string)
	if !ok {
		return nil, fmt.Errorf("a string value is not text")
	}
	return s, nil
}

func decodeInteger(raw any, _ *nameTables, _ int) (any, error) {
	n, ok := raw.(int64)
	if !ok {
		return nil, fmt.Errorf("an integer value is not a number")
	}
	return n, nil
}

func decodeDouble(raw any, _ *nameTables, _ int) (any, error) {
	s, ok := raw.(string)
	if !ok {
		return nil, fmt.Errorf("a double value is not text")
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, fmt.Errorf("a double value is not a number")
	}
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return s, nil // JSON has no infinity and no NaN: the text says it
	}
	return f, nil
}

func decodeArray(raw any, names *nameTables, depth int) (any, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("an array value is not a list")
	}
	out := make([]any, len(list))
	for i, e := range list {
		v, err := decodeCell(e, names, depth)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

func decodeMap(raw any, names *nameTables, depth int) (any, error) {
	list, ok := raw.([]any)
	if !ok || len(list)%2 != 0 {
		return nil, fmt.Errorf("a map value is not a list of pairs")
	}
	out := make(map[string]any, len(list)/2)
	for i := 0; i < len(list); i += 2 {
		k, _ := list[i].(string)
		v, err := decodeCell(list[i+1], names, depth)
		if err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, nil
}

func decodeNode(raw any, names *nameTables, depth int) (any, error) {
	f, ok := raw.([]any)
	if !ok || len(f) != 3 {
		return nil, fmt.Errorf("a node value has not three parts")
	}
	id, _ := f[0].(int64)
	labels := []any{}
	ids, _ := f[1].([]any)
	for _, l := range ids {
		n, _ := l.(int64)
		labels = append(labels, names.label(n))
	}
	props, err := decodeProps(f[2], names, depth)
	if err != nil {
		return nil, err
	}
	return map[string]any{"_type": "node", "id": id, "labels": labels, "properties": props}, nil
}

func decodeEdge(raw any, names *nameTables, depth int) (any, error) {
	f, ok := raw.([]any)
	if !ok || len(f) != 5 {
		return nil, fmt.Errorf("a relationship value has not five parts")
	}
	id, _ := f[0].(int64)
	t, _ := f[1].(int64)
	src, _ := f[2].(int64)
	dst, _ := f[3].(int64)
	props, err := decodeProps(f[4], names, depth)
	if err != nil {
		return nil, err
	}
	return map[string]any{"_type": "relationship", "id": id, "type": names.relType(t), "src": src, "dst": dst, "properties": props}, nil
}

func decodePath(raw any, names *nameTables, depth int) (any, error) {
	f, ok := raw.([]any)
	if !ok || len(f) != 2 {
		return nil, fmt.Errorf("a path value has not two parts")
	}
	nodes, err := decodeCell(f[0], names, depth)
	if err != nil {
		return nil, err
	}
	edges, err := decodeCell(f[1], names, depth)
	if err != nil {
		return nil, err
	}
	return map[string]any{"_type": "path", "nodes": nodes, "relationships": edges}, nil
}

func decodePoint(raw any, _ *nameTables, _ int) (any, error) {
	f, ok := raw.([]any)
	if !ok || len(f) != 2 {
		return nil, fmt.Errorf("a point value has not two parts")
	}
	lat, _ := f[0].(string)
	lon, _ := f[1].(string)
	la, err1 := strconv.ParseFloat(lat, 64)
	lo, err2 := strconv.ParseFloat(lon, 64)
	if err1 != nil || err2 != nil {
		return nil, fmt.Errorf("a point value is not two numbers")
	}
	return map[string]any{"_type": "point", "latitude": la, "longitude": lo}, nil
}

// decodeProps reads the properties of a node or a relationship: [[key number, type, value], ...].
func decodeProps(raw any, names *nameTables, depth int) (map[string]any, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("the properties are not a list")
	}
	out := make(map[string]any, len(list))
	for _, p := range list {
		f, ok := p.([]any)
		if !ok || len(f) != 3 {
			return nil, fmt.Errorf("a property has not three parts")
		}
		key, _ := f[0].(int64)
		kind, _ := f[1].(int64)
		v, err := decodeValue(kind, f[2], names, depth+1)
		if err != nil {
			return nil, err
		}
		out[names.key(key)] = v
	}
	return out, nil
}
