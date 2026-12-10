package kgsql

import (
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The order of the items of a read (REQ-1304, ADR-0223): the keys the caller sorts by, then the columns that make the order complete. A key with nothing (an
// attribute an object has no value of) comes last whichever way the key goes, and the page after a cursor is the rows after the position the cursor holds, as a
// chain of comparisons from the first column to the last, so that the database reads from the place and not from the start.

// orderCol is one column of an order: its name in the statement, how its values compare and which way it goes.
type orderCol struct {
	name  string
	class query.SortClass
	// integer says that the values are whole numbers of the statement (the step), which are bound as such.
	integer bool
	desc    bool
}

func (c orderCol) cast() string {
	switch {
	case c.integer:
		return "bigint"
	case c.class == query.SortNumber:
		return "numeric"
	}
	return "text"
}

// ref is the column as an expression to compare or order by: a text compares by its bytes, as the collation C does and as the snapshots of the store do.
func (c orderCol) ref() string {
	if c.cast() == "text" {
		return c.name + ` COLLATE "C"`
	}
	return c.name
}

// orderBy is the ORDER BY of the columns, the values with nothing last. collate asks for the collation C on the texts; the order by of a union can name only
// columns, so there the columns have the collation already (the statement gives it where it makes them).
func orderBy(cols []orderCol, collate bool) string {
	parts := make([]string, len(cols))
	for i, c := range cols {
		dir := ""
		if c.desc {
			dir = " DESC"
		}
		name := c.name
		if collate {
			name = c.ref()
		}
		parts[i] = name + dir + " NULLS LAST"
	}
	return strings.Join(parts, ", ")
}

// after is the condition that a row stands after the position the values name, one value for each column (nil is nothing).
func (b *binder) after(cols []orderCol, vals []*string) string {
	eq := func(i int) string {
		if vals[i] == nil {
			return cols[i].ref() + " IS NULL"
		}
		return cols[i].ref() + " = " + b.bindText(cols[i], *vals[i])
	}
	var alts []string
	for i, c := range cols {
		if vals[i] == nil {
			continue
		}
		op := ">"
		if c.desc {
			op = "<"
		}
		var conds []string
		for j := 0; j < i; j++ {
			conds = append(conds, eq(j))
		}
		conds = append(conds, "("+c.ref()+" "+op+" "+b.bindText(c, *vals[i])+" OR "+c.ref()+" IS NULL)")
		alts = append(alts, "("+strings.Join(conds, " AND ")+")")
	}
	if len(alts) == 0 {
		return "false"
	}
	return "(" + strings.Join(alts, " OR ") + ")"
}

// bindText binds a value a cursor kept for the column; a text that is no number of the column matches nothing, so the condition is false and not an error.
func (b *binder) bindText(c orderCol, v string) string {
	if c.cast() == "text" {
		return b.bind(v, "text") + ` COLLATE "C"`
	}
	return b.bind(v, c.cast())
}

// sortPlan is one key of the sort of find in the terms of the model.
type sortPlan struct {
	key   query.SortKey
	class query.SortClass
	// props are the property of the attribute in each type that may match, by the number of the type; nil for a field of an item.
	props map[int]model.Property
}

func (sp sortPlan) col(i int) orderCol {
	return orderCol{name: "s" + strconv.Itoa(i), class: sp.class, desc: sp.key.Desc}
}

// planSort resolves the keys of the sort of find against the types that may match.
func (r *Reader) planSort(p *findPlan, keys []query.SortKey, floor model.Sensitivity) error {
	if err := query.CheckSortKeys(keys); err != nil {
		return err
	}
	for _, k := range keys {
		sp := sortPlan{key: k}
		switch k.Field {
		case query.SortObjectID, query.SortDisplayName, query.SortObjectType:
		default:
			sp.props = map[int]model.Property{}
			var props []model.Property
			missing := len(p.candidates) == 0
			for _, t := range p.candidates {
				prop, ok := t.byName[k.Field]
				if !ok {
					missing = true
					break
				}
				props = append(props, prop)
				sp.props[t.typ.TypeNo] = prop
			}
			class, err := query.SortAttribute(k.Field, props, missing, r.ix.kind, floor)
			if err != nil {
				return err
			}
			sp.class = class
		}
		p.sorts = append(p.sorts, sp)
	}
	return nil
}

// planFields checks the attributes the items carry: each is one the types that may match have.
func (r *Reader) planFields(p *findPlan, fields []string) error {
	if len(fields) > query.MaxFindFields {
		return query.FieldsError("an item carries at most %d attributes, not %d", query.MaxFindFields, len(fields))
	}
	if len(fields) == 0 {
		return nil
	}
	p.fields = map[string]bool{}
	for _, name := range fields {
		if query.IsBaseField(name) {
			continue
		}
		known := false
		for _, t := range p.candidates {
			if prop, ok := t.byName[name]; ok {
				known = true
				p.fields[prop.Name] = true
			}
		}
		if !known {
			return query.FieldsError("no attribute %q on the chosen types", name)
		}
	}
	if len(p.fields) == 0 {
		p.fields = nil
	}
	return nil
}

// sortExpr is the value of a key for the rows of one root of the statement.
func (r *Reader) sortExpr(sp sortPlan, root *typeInfo, b *binder) string {
	switch sp.key.Field {
	case query.SortObjectID:
		return "o.ref"
	case query.SortDisplayName:
		return "o.name"
	case query.SortObjectType:
		return r.typeNameExpr("o.type", b)
	}
	var prop model.Property
	ok := false
	if root != nil {
		prop, ok = sp.props[root.typ.TypeNo]
	}
	if !ok {
		return "NULL::" + orderCol{class: sp.class}.cast()
	}
	col := "v." + quote(prop.Name)
	if sp.class == query.SortNumber {
		return col + "::numeric"
	}
	return asText(col, r.ix.kind(prop))
}

// typeNameExpr is the model name of the type a column of the views names by its view.
func (r *Reader) typeNameExpr(col string, b *binder) string {
	var sb strings.Builder
	sb.WriteString("CASE " + col)
	for _, t := range r.ix.all {
		sb.WriteString(" WHEN " + b.bind(t.view, "text") + " THEN " + b.bind(t.typ.Name, "text"))
	}
	sb.WriteString(" END")
	return sb.String()
}

// linkNameExpr is the model name of the link type a column of the statement names by its view.
func (r *Reader) linkNameExpr(col string, b *binder) string {
	var sb strings.Builder
	sb.WriteString("CASE " + col)
	for view, lt := range r.ix.links {
		sb.WriteString(" WHEN " + b.bind(view, "text") + " THEN " + b.bind(lt.Name, "text"))
	}
	sb.WriteString(" END")
	return sb.String()
}
