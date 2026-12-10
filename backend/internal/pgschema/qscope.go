package pgschema

import (
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The scoped set of the query schema (ADR-0204). A caller whose grants name object conditions reads the KG through a second set of schemas whose views are the
// views of the usual set with every source of rows cut by the row scope of the transaction: the setting RowScopeSetting, which only the executor can set
// (the right to set_config is taken back from everyone, and the text of a query that sets is refused), in the form model.RowScope.Setting gives it.
// A caller with no condition reads the usual set and pays nothing for any of this. The views of the scoped set are security barriers, so that no condition
// of the caller runs on a row the scope does not cover: a condition that errors, or a function that notices, never meets a hidden row.

// RowScopeSetting is the setting of the transaction that holds the row scope.
const RowScopeSetting = "praxium.row_scope"

// fn is the name of a function of the scoped set, as the views of every grade of the set call it: it lives in the schema of the lowest grade.
func (g qGen) fn(name string) string {
	return Qualified(ScopedSchemaName(g.kgNo, model.SensitivityOpen, g.watermark), name)
}

// scopeFunctions are the functions the scoped views read the row scope with. They come before the views that call them.
func (g qGen) scopeFunctions() []qObject {
	setting := "(NULLIF(pg_catalog.current_setting('" + RowScopeSetting + "', true), ''))::jsonb"
	var cols []string
	for i := 0; i < model.MaxScopeSlots; i++ {
		v := "r->'v'->" + strconv.Itoa(i)
		cols = append(cols, "CASE WHEN pg_catalog.jsonb_typeof("+v+") = 'array' THEN "+v+" END")
	}
	rules := qObject{What: WhatFunction, Name: FuncScopeRules, Language: "sql", Invoker: true,
		Sig:     "(p_type integer) RETURNS TABLE(v1 jsonb, v2 jsonb, v3 jsonb, v4 jsonb)",
		Body:    "SELECT " + strings.Join(cols, ", ") + " FROM pg_catalog.jsonb_array_elements(COALESCE(" + setting + " -> 'r', '[]'::jsonb)) r WHERE r->'t' @> pg_catalog.to_jsonb(p_type)",
		Comment: "The rules of the row scope of this call for the type with the number: one row for each rule, with the values allowed for each of the four scope keys of the type as a jsonb array of text, or null for a key the rule does not cut by."}
	slot := "SELECT CASE p_slot WHEN 1 THEN v1 WHEN 2 THEN v2 WHEN 3 THEN v3 ELSE v4 END AS a FROM " + g.fn(FuncScopeRules) + "(p_type)"
	hint := qObject{What: WhatFunction, Name: FuncScopeHint, Language: "sql", Invoker: true, Sig: "(p_type integer, p_slot integer) RETURNS text[]",
		Body: "SELECT CASE WHEN NOT EXISTS (SELECT 1 FROM " + g.fn(FuncScopeRules) + "(p_type)) OR EXISTS (SELECT 1 FROM (" + slot + ") s WHERE s.a IS NULL) THEN NULL " +
			"ELSE ARRAY(SELECT DISTINCT u FROM (" + slot + ") s, pg_catalog.jsonb_array_elements_text(s.a) u) END",
		Comment: "The values of a scope key (the slot, from 1) that every rule for the type allows together, which an index can be asked for; null when a rule does not cut by that key."}
	whole := qObject{What: WhatFunction, Name: FuncScopeWhole, Language: "sql", Invoker: true, Sig: "() RETURNS integer[]",
		Body: "SELECT COALESCE(array_agg(DISTINCT t::integer), '{}'::integer[]) FROM pg_catalog.jsonb_array_elements(COALESCE(" + setting + " -> 'r', '[]'::jsonb)) r, " +
			"pg_catalog.jsonb_array_elements_text(r->'t') t WHERE r->'v' = '[null,null,null,null]'::jsonb",
		Comment: "The numbers of the object types that the row scope of this call covers whole."}
	return []qObject{rules, hint, whole, g.scopeOK()}
}

// scopeOK is the function that says whether the row scope covers one object. The scoped views call it for every object they reach by its number (the ends of a
// link, the objects of the registry, the changes): the statement of each type is its own branch of a CASE, so a call plans and runs the one branch of the type of
// the object, and the plan is kept for the session. A view that spelled the branches of every type out would hold a plan of thousands of nodes for each use of
// it. The function runs with the rights of its owner and a fixed search path, because the roles of the grades read no table of the storage; a role may call it
// (the rights to call a function in a view are those of the user of the view). What it tells a caller is only whether its own scope covers an object it names,
// which is whether the object is one of its rows: the grades cut attributes and not rows, so there is no object it may not already read that it could probe for,
// and an object that is hidden by the scope answers as a number that no object has.
func (g qGen) scopeOK() qObject {
	var b strings.Builder
	b.WriteString("BEGIN CASE p_type")
	for _, t := range g.qm.Types {
		no := strconv.Itoa(t.No)
		b.WriteString(" WHEN " + no + " THEN RETURN ")
		if len(t.ScopeSlots) == 0 {
			b.WriteString("EXISTS (SELECT 1 FROM " + g.fn(FuncScopeRules) + "(" + no + "));")
			continue
		}
		b.WriteString("EXISTS (SELECT 1 FROM " + g.rawObjectRows(t.No, "tc") + " WHERE tc.obj_no = p_obj AND " + g.scopePredicate(t.No, g.slotExprs(t, "tc")) + ");")
	}
	b.WriteString(" ELSE RETURN false; END CASE; END")
	return qObject{What: WhatFunction, Name: FuncScopeOK, Language: "plpgsql", Sig: "(p_obj bigint, p_type integer) RETURNS boolean", Body: b.String(),
		Comment: "Whether the row scope of this call covers the object with the number and the type number."}
}

// slotExprs are the expressions of the scope keys of a type, in slot order, read from the document of the alias.
func (g qGen) slotExprs(t qType, alias string) []string {
	var out []string
	for _, no := range t.ScopeSlots {
		for _, a := range t.Docs {
			if a.No == no {
				out = append(out, a.docExpr(alias))
				break
			}
		}
	}
	return out
}

// scopePredicate is the condition that a row of the type, whose scope keys are the slot expressions, is covered by one rule of the row scope: every key the
// rule cuts by has one of its allowed values. A row without a value for a key the rule cuts by is not covered.
func (g qGen) scopePredicate(typeNo int, slots []string) string {
	var conds []string
	for i, e := range slots {
		v := "r.v" + strconv.Itoa(i+1)
		conds = append(conds, "("+v+" IS NULL OR "+v+" ? "+e+")")
	}
	return "EXISTS (SELECT 1 FROM " + g.fn(FuncScopeRules) + "(" + strconv.Itoa(typeNo) + ") r WHERE " + strings.Join(conds, " AND ") + ")"
}

// scopedRows is the rows of one type that the row scope covers, from a table expression of its rows (source) that has the columns obj_no, ref, name, min_grade
// and doc. A type with no scope key is covered whole or not at all, and the condition has no column in it: it is true or false for the whole statement, so the
// table is not read when it is false. A type with scope keys is cut by the values of the keys, and when every rule for the type cuts by one key the rows are
// asked of the index of that key (the first such key): there is one branch for each key that can be asked, and a gate on each that is true for one of them only.
func (g qGen) scopedRows(typeNo int, source, alias string) string {
	t := g.typeByNo(typeNo)
	no := strconv.Itoa(typeNo)
	cols := "t.obj_no, t.ref, t.name, t.min_grade, t.doc"
	from := source + " t"
	exists := "EXISTS (SELECT 1 FROM " + g.fn(FuncScopeRules) + "(" + no + "))"
	slots := g.slotExprs(t, "t")
	if len(slots) == 0 {
		return "(SELECT " + cols + " FROM " + from + " WHERE (SELECT " + exists + ")) " + alias
	}
	pred := g.scopePredicate(typeNo, slots)
	hint := func(k int) string { return g.fn(FuncScopeHint) + "(" + no + ", " + strconv.Itoa(k+1) + ")" }
	var arms, none []string
	for k := range slots {
		gate := strings.Join(append(append([]string{}, none...), hint(k)+" IS NOT NULL"), " AND ")
		arms = append(arms, "SELECT "+cols+" FROM "+from+" WHERE (SELECT "+gate+") AND "+slots[k]+" = ANY("+hint(k)+") AND "+pred)
		none = append(none, hint(k)+" IS NULL")
	}
	arms = append(arms, "SELECT "+cols+" FROM "+from+" WHERE (SELECT "+exists+" AND "+strings.Join(none, " AND ")+") AND "+pred)
	return "(" + strings.Join(arms, " UNION ALL ") + ") " + alias
}

// visibleReg is the condition that the object of a row of the registry (the alias has obj_no and type_no) is one the row scope covers (see scopeOK).
func (g qGen) visibleReg(a string) string {
	return g.fn(FuncScopeOK) + "(" + a + ".obj_no, " + a + ".type_no)"
}

// visibleObjNo is the condition that the object with the number (an SQL value) is one the row scope covers.
func (g qGen) visibleObjNo(x string) string {
	return "EXISTS (SELECT 1 FROM " + g.tbl(TableObject) + " so WHERE so.obj_no = " + x + " AND " + g.visibleReg("so") + ")"
}

// visibleLink is the condition that a row of the links (the alias has src and dst) joins two objects that the row scope covers.
func (g qGen) visibleLink(a string) string {
	return g.visibleObjNo(a+".src") + " AND " + g.visibleObjNo(a+".dst")
}

// visibleLinkNo is the condition that the link with the number is a row of the links that the row scope covers.
func (g qGen) visibleLinkNo(x string) string {
	return "EXISTS (SELECT 1 FROM " + g.rawLinkRows("lk") + " WHERE lk.link_no = " + x + " AND " + g.visibleLink("lk") + ")"
}

// scopedAnd is " AND " and the condition in a scoped set, and nothing in the usual one: the usual views are what they were and cost what they cost.
func (g qGen) scopedAnd(cond string) string {
	if !g.scoped {
		return ""
	}
	return " AND " + cond
}
