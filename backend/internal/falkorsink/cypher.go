package falkorsink

import (
	"context"
	"math"
	"regexp"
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

// DeleteGraph deletes the graph; a graph that is not there is not an error.
func (c *Client) DeleteGraph(ctx context.Context, graph string) error {
	_, err := c.Do(ctx, "GRAPH.DELETE", graph)
	if err != nil && (strings.Contains(err.Error(), "empty key") || strings.Contains(err.Error(), "not exist")) {
		return nil
	}
	return err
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
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return kernel.Errorf(CodeConfig, "a number that is not finite has no literal")
	}
	b.WriteString(strconv.FormatFloat(x, 'f', -1, 64))
	return nil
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
