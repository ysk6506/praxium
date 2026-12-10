package pgschema

import (
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// qComment is the comment of one column of a view.
type qComment struct{ Column, Text string }

// qObject is one view or function of a query schema, without the schema it goes into: the text that two grades compare to see
// whether the higher one needs one of its own, and what makes the statements for a schema.
type qObject struct {
	What     string // WhatView or WhatFunction
	Name     string
	Sig      string // a function: the arguments and what it returns, as they stand after its name
	Language string // a function: sql or plpgsql
	Invoker  bool   // a function: runs with the rights and the search path of the caller (the graph functions) and not those of its owner
	Barrier  bool   // a view: a security barrier, so that no condition of the caller runs on a row before the conditions of the view (the scoped views)
	Body     string // a view: the query; a function: the body
	Comment  string
	Columns  []qComment
}

// key is what two objects are compared by.
func (o qObject) key() string {
	var b strings.Builder
	b.WriteString(o.What + "\x00" + o.Name + "\x00" + o.Sig + "\x00" + o.Language + "\x00" + strconv.FormatBool(o.Invoker) + "\x00" + strconv.FormatBool(o.Barrier) + "\x00" + o.Body + "\x00" + o.Comment)
	for _, c := range o.Columns {
		b.WriteString("\x00" + c.Column + "\x00" + c.Text)
	}
	return b.String()
}

// bodyTag is the quote of the body of a function. A body has only names that were checked and numbers, so it never holds it.
const bodyTag = "$qb$"

// statement is the SQL that makes the object in a schema: the object, what a function needs to be closed to the public, and the
// comments. Several statements go in one text, so a view with its columns' comments is one step.
func (o qObject) statement(schema string) string {
	q := Qualified(schema, o.Name)
	var b strings.Builder
	if o.What == WhatView {
		options := ""
		if o.Barrier {
			options = " WITH (security_barrier = true)"
		}
		b.WriteString("CREATE VIEW " + q + options + " AS " + o.Body + ";\n")
		b.WriteString("COMMENT ON VIEW " + q + " IS " + QuoteLiteral(o.Comment) + ";\n")
		for _, c := range o.Columns {
			b.WriteString("COMMENT ON COLUMN " + q + "." + QuoteIdent(c.Column) + " IS " + QuoteLiteral(c.Text) + ";\n")
		}
		return b.String()
	}
	args := q + o.argTypes()
	mode := " STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS "
	if o.Invoker {
		mode = " STABLE SECURITY INVOKER AS "
	}
	b.WriteString("CREATE FUNCTION " + q + o.Sig + " LANGUAGE " + o.Language + mode + bodyTag + o.Body + bodyTag + ";\n")
	b.WriteString("REVOKE EXECUTE ON FUNCTION " + args + " FROM PUBLIC;\n")
	b.WriteString("COMMENT ON FUNCTION " + args + " IS " + QuoteLiteral(o.Comment) + ";\n")
	return b.String()
}

// argTypes is the argument list of a function for a statement that names it: the types of the arguments, in parentheses.
func (o qObject) argTypes() string {
	open := strings.Index(o.Sig, "(")
	end := strings.Index(o.Sig, ")")
	if strings.TrimSpace(o.Sig[open+1:end]) == "" {
		return "()"
	}
	args := strings.Split(o.Sig[open+1:end], ",")
	for i, a := range args {
		if d := strings.Index(a, " DEFAULT "); d >= 0 {
			a = a[:d]
		}
		fields := strings.Fields(a)
		args[i] = fields[len(fields)-1]
	}
	return "(" + strings.Join(args, ", ") + ")"
}

// qGen makes the objects of one query schema set for one grade.
type qGen struct {
	qm        qModel
	grade     gradeView
	store     string // the storage schema of the KG
	watermark bool   // the set for a large apply: it shows the KG as of the read watermark
	kgNo      int64  // the number of the KG, which names the schemas the scoped views read their functions from
	scoped    bool   // the set for callers whose rows are cut by object conditions (ADR-0204): every source of rows is cut by the row scope of the transaction
}

func (g qGen) tbl(name string) string { return Qualified(g.store, name) }

// PinSetting is the setting of the transaction that pins a read of the set for a large apply to a change number that is older than the
// read watermark (ADR-0198): the executor sets it for the transaction, and only the executor can (the right to set_config is taken back
// from everyone, and the text of a query that sets is refused). Empty or not set, the set shows the KG as of the read watermark.
const PinSetting = "praxium.read_at"

// pinned is the condition, as a value the planner takes once, that the transaction reads the KG as of an older change number.
const pinned = "COALESCE(current_setting('" + PinSetting + "', true), '') <> ''"

// readWatermark is the change number the set for a large apply shows the KG as of: the read watermark of the KG as a value that the planner
// takes once for the whole statement, or the change number a pinned read names (ADR-0198).
func (g qGen) readWatermark() string {
	return "(SELECT COALESCE(NULLIF(current_setting('" + PinSetting + "', true), '')::bigint, readable_through) FROM " + g.tbl(TableHead) + ")"
}

// stateRows is where the rows of a table of the volatile values come from. Those values have no history, so a pinned read has none of
// them and never the current ones mixed in (kg-queries.md 4).
func (g qGen) stateRows(table string) string {
	if !g.watermark {
		return g.tbl(table)
	}
	return "(SELECT * FROM " + g.tbl(table) + " WHERE NOT " + pinned + ")"
}

// gradeText is the text of an evidence grade from the number the tables keep.
func gradeText(col string) string {
	var b strings.Builder
	b.WriteString("CASE " + col)
	list := model.Grades()
	for i, grade := range list[:len(list)-1] {
		b.WriteString(" WHEN " + strconv.Itoa(i) + " THEN " + QuoteLiteral(string(grade)))
	}
	b.WriteString(" ELSE " + QuoteLiteral(string(list[len(list)-1])) + " END")
	return b.String()
}

// objectRows is where the rows of the objects of a type come from, with the columns obj_no, ref, name, min_grade and doc: the table
// of the type, or for the set of a large apply the rows as of the read watermark. In a scoped set it is the rows the row scope covers.
func (g qGen) objectRows(typeNo int, alias string) string {
	if g.scoped {
		return g.scopedRows(typeNo, g.rawObjectSource(typeNo), alias)
	}
	return g.rawObjectRows(typeNo, alias)
}

// rawObjectSource is the rows of the type as a table expression with no alias.
func (g qGen) rawObjectSource(typeNo int) string {
	if !g.watermark {
		return g.tbl(TypeTable(typeNo))
	}
	return "(" + g.rawObjectRowsAt(typeNo, g.readWatermark()) + ")"
}

// rawObjectRows is objectRows with nothing cut by a row scope.
func (g qGen) rawObjectRows(typeNo int, alias string) string {
	if !g.watermark {
		return g.tbl(TypeTable(typeNo)) + " " + alias
	}
	return "(" + g.rawObjectRowsAt(typeNo, g.readWatermark()) + ") " + alias
}

// objectRowsAt is the rows of the objects of a type as they stood at a change number: the open rows from then on and the rows of the
// history that cover the number. at is an SQL value. In a scoped set it is the rows the row scope covers.
func (g qGen) objectRowsAt(typeNo int, at string) string {
	raw := g.rawObjectRowsAt(typeNo, at)
	if !g.scoped {
		return raw
	}
	return "SELECT t.obj_no, t.ref, t.name, t.min_grade, t.doc FROM " + g.scopedRows(typeNo, "("+raw+")", "t")
}

// rawObjectRowsAt is objectRowsAt with nothing cut by a row scope.
func (g qGen) rawObjectRowsAt(typeNo int, at string) string {
	cols := "t.obj_no, t.ref, t.name, t.min_grade, t.doc"
	hist := "h.obj_no, o.ref, h.name, h.min_grade, h.doc"
	return "SELECT " + cols + " FROM " + g.tbl(TypeTable(typeNo)) + " t WHERE t.seq_from <= " + at +
		" UNION ALL SELECT " + hist + " FROM " + g.tbl(TableObjectHist) + " h JOIN " + g.tbl(TableObject) + " o ON o.obj_no = h.obj_no" +
		" WHERE h.type_no = " + strconv.Itoa(typeNo) + " AND h.seq_from <= " + at + " AND h.seq_to > " + at
}

// linkRows is where the rows of the links come from, with the columns link_no, type_no, src, dst, grade, basis and doc. In a scoped set a link is a
// row only when both of the objects it joins are rows the row scope covers: a link whose one end is hidden is not there, and says nothing of the end.
func (g qGen) linkRows(alias string) string {
	if g.scoped {
		return "(SELECT lk.* FROM " + g.rawLinkRows("lk") + " WHERE " + g.visibleLink("lk") + ") " + alias
	}
	return g.rawLinkRows(alias)
}

// rawLinkRows is linkRows with nothing cut by a row scope.
func (g qGen) rawLinkRows(alias string) string {
	if !g.watermark {
		return g.tbl(TableLink) + " " + alias
	}
	at := g.readWatermark()
	cols := "link_no, type_no, src, dst, grade, basis, doc"
	return "(SELECT " + cols + " FROM " + g.tbl(TableLink) + " WHERE seq_from <= " + at +
		" UNION ALL SELECT " + cols + " FROM " + g.tbl(TableLinkHist) + " WHERE seq_from <= " + at + " AND seq_to > " + at + ") " + alias
}

// alive is the condition that the registry row of an object (alias o) is of an object that exists.
func (g qGen) alive(o string) string {
	if !g.watermark {
		return o + ".retired_seq IS NULL"
	}
	at := g.readWatermark()
	return o + ".seq_from <= " + at + " AND (" + o + ".retired_seq IS NULL OR " + o + ".retired_seq > " + at + ")"
}

// shown are the properties among attrs that a view of the grade shows.
func (g qGen) shown(attrs []qAttr) []qAttr {
	var out []qAttr
	for _, a := range attrs {
		if g.grade.shows(a.No) {
			out = append(out, a)
		}
	}
	return out
}

// columns are the attributes the grade sees that a view of a type has as columns: a deprecated property is left out of
// the views and the functions of the types and stays in the common views (attribute, value_change) and in the detail of
// an object (ADR-0142 decision 23, ADR-0163).
func (g qGen) columns(attrs []qAttr) []qAttr {
	var out []qAttr
	for _, a := range g.shown(attrs) {
		if !a.Deprecated {
			out = append(out, a)
		}
	}
	return out
}

// pair is a name and the expression of its entry, for a document that has the properties by name.
type pair struct{ name, expr string }

// objectOf puts the pairs into one jsonb object. A pair whose expression is null is not in it. jsonb_build_object takes at most
// fifty pairs, so a long list is built in parts that are put together.
func objectOf(pairs []pair) string {
	if len(pairs) == 0 {
		return "'{}'::jsonb"
	}
	const part = 20
	var parts []string
	for len(pairs) > 0 {
		n := min(part, len(pairs))
		var args []string
		for _, p := range pairs[:n] {
			args = append(args, QuoteLiteral(p.name)+", "+p.expr)
		}
		parts = append(parts, "jsonb_build_object("+strings.Join(args, ", ")+")")
		pairs = pairs[n:]
	}
	return "jsonb_strip_nulls(" + strings.Join(parts, " || ") + ")"
}

// entryOf is where the entry of an attribute is for each place a value can be kept: the document, the common state, the state of the
// type.
func entryOf(a qAttr, doc, common, own string) string {
	switch {
	case !a.Volatile:
		return "(" + doc + "->'" + strconv.Itoa(a.No) + "')"
	case common != "":
		return "(" + common + ".prov->'" + strconv.Itoa(a.No) + "')"
	}
	return "(" + own + ".prov->'" + strconv.Itoa(a.No) + "')"
}

// attrComment is the comment of a column of a property: what the model says, the unit, the values an enumeration has.
func attrComment(a qAttr) string {
	text := a.Desc
	if text == "" {
		text = "The attribute " + a.Name + "."
	}
	if a.Unit != "" {
		text += " Unit: " + a.Unit + "."
	}
	if len(a.Enum) > 0 {
		text += " Values: " + strings.Join(a.Enum, ", ") + "."
	}
	return text
}
