package kgsql

import (
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// binder gives the values of a statement their places: a value is never written into the text, it is bound.
type binder struct{ args []any }

// bind puts a value among the arguments and says its place, with the cast the place needs when there is one.
func (b *binder) bind(v any, cast string) string {
	b.args = append(b.args, v)
	p := "$" + strconv.Itoa(len(b.args))
	if cast != "" {
		p += "::" + cast
	}
	return p
}

// in is the list of places of values, for IN.
func (b *binder) in(vals []string) string {
	places := make([]string, len(vals))
	for i, v := range vals {
		places[i] = b.bind(v, "text")
	}
	return "(" + strings.Join(places, ", ") + ")"
}

// condition is the test of one filter on a column of a view of a type, by the kind of the value the column holds. A value that the column cannot hold
// (a word for a whole number) matches nothing, as it does not in the value text the filters were first written for.
func (b *binder) condition(col string, kind model.BaseKind, a query.AttrFilter) string {
	switch a.Op {
	case query.OpEquals:
		return b.compare(col, kind, "=", a.Values[0])
	case query.OpIn:
		var alts []string
		for _, v := range a.Values {
			alts = append(alts, b.compare(col, kind, "=", v))
		}
		return "(" + strings.Join(alts, " OR ") + ")"
	case query.OpPrefix:
		return "starts_with(" + asText(col, kind) + ", " + b.bind(a.Values[0], "text") + ")"
	}
	var parts []string
	if a.Values[0] != "" {
		parts = append(parts, b.compare(col, kind, ">=", a.Values[0]))
	}
	if a.Values[1] != "" {
		parts = append(parts, b.compare(col, kind, "<=", a.Values[1]))
	}
	return "(" + strings.Join(parts, " AND ") + ")"
}

// asText is the text a column is compared with for a prefix: the form the value has in a document.
func asText(col string, kind model.BaseKind) string {
	if kind == model.BaseTime {
		return `to_char(` + col + ` AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`
	}
	return col + "::text"
}

// compare is one comparison of a column with a value written as text.
func (b *binder) compare(col string, kind model.BaseKind, op, val string) string {
	switch kind {
	case model.BaseInteger, model.BaseQuantity, model.BaseNumber:
		return b.compareNumber(col, kind, op, val)
	case model.BaseBoolean:
		if (val != "true" && val != "false") || op != "=" {
			return "false"
		}
		return col + " = " + b.bind(val, "boolean")
	case model.BaseTime:
		if _, err := time.Parse(time.RFC3339, val); err != nil {
			return "false"
		}
		return col + " " + op + " " + b.bind(val, "timestamptz")
	case model.BaseList, model.BaseMap:
		if op != "=" {
			return "false"
		}
		return col + "::text = " + b.bind(val, "text")
	}
	return col + ` COLLATE "C" ` + op + " " + b.bind(val, "text")
}

// compareNumber compares a numeric column with a number written as text; a text that is no number, or a fraction compared for equality with an integer, matches nothing.
func (b *binder) compareNumber(col string, kind model.BaseKind, op, val string) string {
	r, ok := new(big.Rat).SetString(val)
	if !ok || val == "" {
		return "false"
	}
	if kind == model.BaseInteger && !r.IsInt() && op == "=" {
		return "false"
	}
	return col + "::numeric " + op + " " + b.bind(val, "numeric")
}
