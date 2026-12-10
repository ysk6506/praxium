package kgsql

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// attrCond is a condition on an attribute, with the property it is for in each type that has it.
type attrCond struct {
	query.AttrFilter
	byType map[int]model.Property
}

// findPlan is what a find asks, in the terms of the model.
type findPlan struct {
	// types are the model names of the types the objects may be of: nil is every type.
	types map[string]bool
	// typed says the question named an object type, which matched_on then says.
	typed      bool
	traitTypes bool
	attrs      []attrCond
	ident      *model.IdentifierScheme
	identValue string
	text       string
	// candidates are the types that may match: the named types and their subtypes, the types of the trait, the types that have every attribute.
	candidates []*typeInfo
	sorts      []sortPlan
	// fields are the attributes (by the name of the property) the items carry.
	fields map[string]bool
}

// Find is the read of the objects that match: the count of them by type, and with the shape items the page of them after the cursor. The page is read in
// the order of the ids of the objects.
func (r *Reader) Find(ctx context.Context, who kgread.Who, in query.FindInput) (query.Answer[query.FindData], error) {
	var zero query.Answer[query.FindData]
	if in.ScopeID != "" {
		return zero, kernel.Errorf(query.CodeScopeUnsupported, "scope_id needs stored scopes, which do not exist yet")
	}
	p, err := r.planFind(who, in)
	if err != nil {
		return zero, err
	}
	fp := query.Fingerprint("find", in.ObjectType, in.IncludeSubtypes == nil || *in.IncludeSubtypes, in.Trait, attrParts(in.Attributes), identPart(in.Identifier), in.Text,
		in.View, in.KGVersionID, seqPart(in.ChangeSeq), in.Shape, query.SortParts(in.Sort), query.NamesPart(in.Fields))
	cur, err := cursorOf(&in.Common, fp)
	if err != nil {
		return zero, err
	}
	f, err := r.begin(ctx, who, in.Common)
	if err != nil {
		return zero, err
	}
	f.cur = cur
	b := &binder{}
	sql, paged := r.findSQL(f, p, b)
	res, err := r.run(ctx, f, sql, b.args, 0)
	if err != nil {
		return zero, err
	}
	counts := map[string]int{}
	var items []query.FindItem
	var vals []query.CursorTexts
	total := 0
	use := query.NewUsage(r.cfg.Clock.Now())
	width := len(p.sorts)
	for _, row := range res.Rows {
		name := r.ix.typeOfView(text(row[1]))
		if text(row[0]) == "c" {
			n := int(whole(row[2]))
			counts[name] += n
			total += n
			continue
		}
		it := query.FindItem{ObjectID: text(row[4]), ObjectType: name, DisplayName: text(row[5]), MatchedOn: matchedOn(p)}
		if len(items) < f.c.Limit {
			if err := r.findAttributes(f, p, &it, r.ix.byView[text(row[1])], row[7+width], use); err != nil {
				return zero, err
			}
		}
		var sv query.CursorTexts
		if err := document(row[6+width], &sv); err != nil {
			return zero, kernel.Wrap(kernel.CodeInternal, err, "the sort values of an item do not parse")
		}
		items = append(items, it)
		vals = append(vals, sv)
	}
	data := query.FindData{CountsByType: sortedCounts(counts)}
	rc := query.ResultComplete{Total: total}
	if paged {
		if len(items) > f.c.Limit {
			items = items[:f.c.Limit]
			reason := "limit"
			rc.Truncated, rc.Reason = true, &reason
			next := query.Cursor{Gen: res.Generation, Query: fp, After: items[len(items)-1].ObjectID}
			if width > 0 {
				next.Vals = vals[f.c.Limit-1]
			}
			text := next.Encode()
			rc.NextCursor = &text
		}
		if items == nil {
			items = []query.FindItem{}
		}
		data.Items = items
		rc.Returned = len(items)
	}
	return query.Answer[query.FindData]{Meta: r.envelope(f, res, rc, use), Data: data}, nil
}

// findAttributes puts the attributes the question asked for on an item, from the detail of the object: those of the property names alone, so only they count as
// read.
func (r *Reader) findAttributes(f *frame, p *findPlan, it *query.FindItem, info *typeInfo, detail any, use *query.Usage) error {
	if p.fields == nil || info == nil {
		return nil
	}
	attrs, _, err := r.attributes(f, info, detail, use, p.fields)
	it.Attributes = attrs
	return err
}

// cursorOf takes the cursor of a later page out of the input and holds the question to the generation it was issued in: a cursor of another generation
// is refused when the statement is run (conflict.generation_changed, REQ-237).
func cursorOf(c *query.Common, fp string) (*query.Cursor, error) {
	if c.Cursor == "" {
		return nil, nil
	}
	cur, err := query.DecodeCursor(c.Cursor, fp)
	if err != nil {
		return nil, err
	}
	if c.Generation == 0 {
		c.Generation = cur.Gen
	} else if c.Generation != cur.Gen {
		return nil, kernel.Errorf(graph.CodeGenerationChanged, "the cursor is of generation %d, the question expects %d", cur.Gen, c.Generation)
	}
	return &cur, nil
}

func attrParts(fs []query.AttrFilter) []any {
	out := []any{}
	for _, a := range fs {
		vals := []any{}
		for _, v := range a.Values {
			vals = append(vals, v)
		}
		out = append(out, []any{a.Name, a.Op, vals})
	}
	return out
}

func identPart(i *query.IdentifierFilter) []any {
	if i == nil {
		return []any{}
	}
	return []any{i.Scheme, i.Value}
}

func seqPart(s *int64) string {
	if s == nil {
		return ""
	}
	return strconv.FormatInt(*s, 10)
}

func sortedCounts(m map[string]int) []query.TypeCount {
	out := make([]query.TypeCount, 0, len(m))
	for t, n := range m {
		out = append(out, query.TypeCount{ObjectType: t, Count: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ObjectType < out[j].ObjectType })
	return out
}

func matchedOn(p *findPlan) []string {
	on := []string{}
	if p.typed {
		on = append(on, "object_type")
	}
	if p.traitTypes {
		on = append(on, "trait")
	}
	for _, c := range p.attrs {
		on = append(on, "attribute:"+c.Name)
	}
	if p.ident != nil {
		on = append(on, "identifier:"+p.ident.Name)
	}
	if p.text != "" {
		on = append(on, "text")
	}
	return on
}

// planFind turns the input into the terms of the model, and refuses what cannot be asked: a type or a trait that is not there, a condition on an attribute that
// the caller may not read, that is volatile or deprecated, or that no chosen type has.
func (r *Reader) planFind(who kgread.Who, in query.FindInput) (*findPlan, error) {
	p := &findPlan{text: strings.ToLower(in.Text)}
	cands, err := r.typeCandidates(p, in)
	if err != nil {
		return nil, err
	}
	for _, a := range in.Attributes {
		c, err := r.planAttr(who, a, cands)
		if err != nil {
			return nil, err
		}
		p.attrs = append(p.attrs, c)
	}
	p.candidates = withEveryAttribute(cands, p.attrs)
	if in.Identifier != nil {
		scheme, ok := r.reg.IdentifierSchemeByName(in.Identifier.Scheme)
		if !ok {
			return nil, query.InputError("identifier.scheme", "no identifier scheme %q; the schemes are: %s", in.Identifier.Scheme, strings.Join(r.reg.IdentifierSchemeNames(), ", "))
		}
		p.ident, p.identValue = &scheme, query.TidyIdentifier(scheme, in.Identifier.Value)
	}
	if p.types != nil || len(p.attrs) > 0 || p.text != "" {
		p.types = map[string]bool{}
		for _, t := range p.candidates {
			p.types[t.typ.Name] = true
		}
	}
	if err := r.planSort(p, in.Sort, who.Grade); err != nil {
		return nil, err
	}
	if err := r.planFields(p, in.Fields); err != nil {
		return nil, err
	}
	return p, nil
}

// typeCandidates narrows the types by the type and the trait of the input, and notes in the plan what narrowed them.
func (r *Reader) typeCandidates(p *findPlan, in query.FindInput) ([]*typeInfo, error) {
	cands := r.ix.all
	if in.ObjectType != "" {
		var err error
		if cands, err = r.underType(in); err != nil {
			return nil, err
		}
		p.types = map[string]bool{}
		p.typed = true
	}
	if in.Trait != "" {
		tr, ok := r.reg.TraitByName(in.Trait)
		if !ok {
			return nil, query.InputError("trait", "no trait %q", in.Trait)
		}
		var kept []*typeInfo
		for _, t := range cands {
			if t.traits[tr.ID] {
				kept = append(kept, t)
			}
		}
		cands, p.traitTypes = kept, true
		if p.types == nil {
			p.types = map[string]bool{}
		}
	}
	return cands, nil
}

// underType is the type the input names and, unless the input leaves them out, the types below it.
func (r *Reader) underType(in query.FindInput) ([]*typeInfo, error) {
	root, ok := r.ix.byName[in.ObjectType]
	if !ok {
		return nil, query.InputError("object_type", "no object type %q", in.ObjectType)
	}
	sub := in.IncludeSubtypes == nil || *in.IncludeSubtypes
	var out []*typeInfo
	for _, t := range r.ix.all {
		if t.typ.ID == root.typ.ID || sub && t.ancestors[root.typ.ID] {
			out = append(out, t)
		}
	}
	return out, nil
}

// withEveryAttribute keeps the types that have every attribute a condition names.
func withEveryAttribute(cands []*typeInfo, attrs []attrCond) []*typeInfo {
	var out []*typeInfo
	for _, t := range cands {
		ok := true
		for _, c := range attrs {
			if _, has := c.byType[t.typ.TypeNo]; !has {
				ok = false
			}
		}
		if ok {
			out = append(out, t)
		}
	}
	return out
}

// checkOp refuses an operation outside the four, or one with the wrong number of values.
func checkOp(a query.AttrFilter) error {
	switch a.Op {
	case query.OpEquals, query.OpPrefix:
		if len(a.Values) != 1 {
			return query.InputError("attributes", "%s on %q takes one value", a.Op, a.Name)
		}
	case query.OpIn:
		if len(a.Values) == 0 {
			return query.InputError("attributes", "in on %q takes at least one value", a.Name)
		}
	case query.OpRange:
		if len(a.Values) != 2 || a.Values[0] == "" && a.Values[1] == "" {
			return query.InputError("attributes", "range on %q takes a lower and an upper bound, one of them may be empty", a.Name)
		}
	default:
		return kernel.Errorf(query.CodeFilterOp, "operation %q is not equals, in, prefix or range", a.Op)
	}
	return nil
}

func (r *Reader) planAttr(who kgread.Who, a query.AttrFilter, cands []*typeInfo) (attrCond, error) {
	c := attrCond{AttrFilter: a, byType: map[int]model.Property{}}
	if err := checkOp(a); err != nil {
		return c, err
	}
	for _, t := range cands {
		prop, ok := t.byName[a.Name]
		if !ok {
			continue
		}
		if prop.EffectiveHistory() == model.HistoryVolatile {
			return c, kernel.Errorf(query.CodeVolatileFilter, "attribute %q is volatile; filters on volatile attributes are not served yet", a.Name)
		}
		if query.SensitivityRank(prop.EffectiveSensitivity()) > query.SensitivityRank(who.Grade) {
			return c, kernel.Errorf(query.CodeHiddenFilter, "attribute %q is above what the caller may read", a.Name)
		}
		if prop.IsDeprecated() {
			return c, kernel.Errorf(query.CodeDeprecatedFilter, "attribute %q is deprecated: it is no longer filtered on; its values stay in the detail of an object and in the history", a.Name)
		}
		c.byType[t.typ.TypeNo] = prop
	}
	if len(c.byType) == 0 {
		return c, kernel.Errorf(query.CodeFilterField, "no attribute %q on the chosen types", a.Name)
	}
	return c, nil
}

// roots are the types that start a view of the statement: of the types that may match, those whose parent may not. The view of a type has the objects of the
// types below it, so a root covers them.
func roots(cands []*typeInfo) []*typeInfo {
	in := map[model.ObjectTypeID]bool{}
	for _, t := range cands {
		in[t.typ.ID] = true
	}
	var out []*typeInfo
	for _, t := range cands {
		if t.typ.Parent.IsZero() || !in[t.typ.Parent] {
			out = append(out, t)
		}
	}
	return out
}

// textColumns are the properties of a type whose values a text is looked for in: strings the caller may read that are not deprecated or volatile.
func (r *Reader) textColumns(who kgread.Who, t *typeInfo) []string {
	visible := pgschema.VisibleAttrNos(r.reg, who.Grade)
	var cols []string
	for _, prop := range r.reg.EffectiveProperties(t.typ.ID) {
		switch r.ix.kind(prop) {
		case model.BaseString, model.BaseEnum, model.BaseRef:
		default:
			continue
		}
		if !visible[prop.AttrNo] || prop.IsDeprecated() || prop.EffectiveHistory() == model.HistoryVolatile || prop.Name == "name" {
			continue
		}
		cols = append(cols, prop.Name)
	}
	sort.Strings(cols)
	return cols
}

// findSQL writes the statement of a find: the rows of the matching objects, counted by type, and with the shape items the page after the cursor in the order of
// the sort (the object ids when it has none). paged says that the statement asks for a page. The statement is one, so the counts and the page are of one state of the KG.
func (r *Reader) findSQL(f *frame, p *findPlan, b *binder) (string, bool) {
	paged := f.c.Shape == query.ShapeItems
	var parts []string
	if p.types == nil {
		parts = append(parts, r.findPart(f, p, nil, b))
	} else {
		for _, root := range roots(p.candidates) {
			parts = append(parts, r.findPart(f, p, root, b))
		}
	}
	if len(parts) == 0 {
		empty := "SELECT NULL::bigint AS id, NULL::text AS ref, NULL::text AS type, NULL::text AS name"
		for i, sp := range p.sorts {
			empty += ", NULL::" + sp.col(i).cast() + " AS " + sp.col(i).name
		}
		parts = []string{empty + " WHERE false"}
	}
	cols := make([]orderCol, 0, len(p.sorts)+1)
	var names, nulls, texts []string
	for i, sp := range p.sorts {
		c := sp.col(i)
		cols = append(cols, c)
		names = append(names, "p."+c.name)
		nulls = append(nulls, "NULL::"+c.cast()+" AS "+c.name)
		texts = append(texts, "p."+c.name+"::text")
	}
	cols = append(cols, orderCol{name: "ref"})
	sv := "'[]'::jsonb"
	if len(texts) > 0 {
		sv = "jsonb_build_array(" + strings.Join(texts, ", ") + ")"
	}
	detail := "NULL::jsonb"
	if p.fields != nil {
		detail = "object_detail(p.id)"
	}
	var sb strings.Builder
	sb.WriteString("WITH m AS (\n" + strings.Join(parts, "\nUNION ALL\n") + "\n)\n")
	counts := "SELECT 'c' AS k, type, count(*)::bigint AS n, NULL::bigint AS id, NULL::text AS ref, NULL::text AS name"
	for _, n := range nulls {
		counts += ", " + n
	}
	sb.WriteString(counts + ", NULL::jsonb AS sv, NULL::jsonb AS detail FROM m GROUP BY type")
	if paged {
		after := ""
		if f.cur != nil {
			vals := []*string(f.cur.Vals)
			if len(vals) != len(p.sorts) {
				vals = make([]*string, len(p.sorts))
			}
			vals = append(append([]*string{}, vals...), &f.cur.After)
			after = " WHERE " + b.after(cols, vals)
		}
		sel := "SELECT 'i', p.type, NULL::bigint, p.id, p.ref, p.name"
		for _, n := range names {
			sel += ", " + n
		}
		sb.WriteString("\nUNION ALL\n(" + sel + ", " + sv + ", " + detail + " FROM (SELECT * FROM m" + after + " ORDER BY " + orderBy(cols, true) + " LIMIT " + b.bind(f.c.Limit+1, "bigint") + ") p)")
	}
	sb.WriteString("\nORDER BY k, " + orderBy(cols, false) + ", type")
	return sb.String(), paged
}

// findPart is the rows of one root of the statement: the object and the value of each key of the sort.
func (r *Reader) findPart(f *frame, p *findPlan, root *typeInfo, b *binder) string {
	var conds []string
	typed := root != nil && (len(p.attrs) > 0 || p.text != "" || p.sortsAttribute())
	if root != nil {
		conds = append(conds, "o.type IN "+b.in(r.viewsOf(p, root)))
	}
	for _, c := range p.attrs {
		prop := c.byType[root.typ.TypeNo]
		cond := b.condition("v."+quote(prop.Name), r.ix.kind(prop), c.AttrFilter)
		if f.c.View == query.ViewAsDesigned {
			cond += " AND " + designedBasis("v.provenance->"+b.bind(prop.Name, "text")+"->>'b'")
		}
		conds = append(conds, cond)
	}
	if p.text != "" {
		needle := b.bind(p.text, "text")
		alts := []string{"position(" + needle + " in lower(o.name)) > 0"}
		for _, col := range r.textColumns(f.who, root) {
			alts = append(alts, "position("+needle+" in lower(v."+quote(col)+")) > 0")
		}
		conds = append(conds, "("+strings.Join(alts, " OR ")+")")
	}
	if p.ident != nil {
		conds = append(conds, "o.id IN (SELECT i.id FROM identifier i WHERE i.scheme = "+b.bind(p.ident.ID.String(), "text")+" AND i.value = "+b.bind(p.identValue, "text")+")")
	}
	from := "object o"
	if typed {
		from += " JOIN " + quote(root.view) + " v ON v.id = o.id"
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	sel := "SELECT o.id AS id, o.ref AS ref, o.type AS type, o.name AS name"
	for i, sp := range p.sorts {
		expr := r.sortExpr(sp, root, b)
		if sp.col(i).cast() == "text" {
			expr = "(" + expr + `) COLLATE "C"`
		}
		sel += ", " + expr + " AS " + sp.col(i).name
	}
	return sel + " FROM " + from + where
}

// sortsAttribute says whether a key of the sort is an attribute, which is read from the view of the type.
func (p *findPlan) sortsAttribute() bool {
	for _, sp := range p.sorts {
		if sp.props != nil {
			return true
		}
	}
	return false
}

// viewsOf are the names the views say for the types a root covers that may match.
func (r *Reader) viewsOf(p *findPlan, root *typeInfo) []string {
	var out []string
	for _, t := range p.candidates {
		if t.ancestors[root.typ.ID] {
			out = append(out, t.view)
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		out = []string{root.view}
	}
	return out
}
