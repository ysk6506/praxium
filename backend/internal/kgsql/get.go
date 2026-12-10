package kgsql

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// Get is the read of one object, by its id or by an identifier it holds, with the parts the include list names. The attributes come as the database keeps them:
// each with its value, its evidence grade and basis and the time the source saw it. An attribute the grade of the caller does not see is not in the answer
// (REQ-253: the column is not in the schema of that grade).
func (r *Reader) Get(ctx context.Context, who kgread.Who, in query.GetInput) (query.Answer[query.GetData], error) {
	var zero query.Answer[query.GetData]
	inc, err := parseInclude(in.Include)
	if err != nil {
		return zero, err
	}
	scheme, err := r.getScheme(in)
	if err != nil {
		return zero, err
	}
	f, err := r.begin(ctx, who, in.Common)
	if err != nil {
		return zero, err
	}
	b := &binder{}
	res, err := r.run(ctx, f, r.getSQL(f, in, scheme, inc, b), b.args, 0)
	if err != nil {
		return zero, err
	}
	r.observe(ctx, f, inc)
	row, info, err := r.getRow(res, in)
	if err != nil {
		return zero, err
	}
	data := query.GetData{Object: query.ObjectRef{ObjectID: text(row[2]), ObjectType: r.ix.typeOfView(text(row[3])), DisplayName: text(row[4])}, Valid: query.Valid{FromChangeSeq: whole(row[8])}}
	use := query.NewUsage(r.cfg.Clock.Now())
	if err := r.getParts(f, &data, row, info, inc, use); err != nil {
		return zero, err
	}
	return query.Answer[query.GetData]{Meta: r.envelope(f, res, query.ResultComplete{Total: 1, Returned: 1}, use), Data: data}, nil
}

// getScheme checks that the question names an object by its id or by one identifier, and finds the scheme of the identifier.
func (r *Reader) getScheme(in query.GetInput) (model.IdentifierScheme, error) {
	var scheme model.IdentifierScheme
	switch {
	case in.ObjectID != "" && in.Identifier != nil:
		return scheme, query.InputError("object_id", "give object_id or identifier, not both")
	case in.ObjectID == "" && in.Identifier == nil:
		return scheme, query.InputError("object_id", "give object_id or identifier")
	case in.Identifier != nil:
		var ok bool
		if scheme, ok = r.reg.IdentifierSchemeByName(in.Identifier.Scheme); !ok {
			return scheme, query.InputError("identifier.scheme", "no identifier scheme %q; the schemes are: %s", in.Identifier.Scheme, strings.Join(r.reg.IdentifierSchemeNames(), ", "))
		}
	}
	return scheme, nil
}

// observe learns when each source was last read in full, when the read is of the head and attributes are asked for: a value that did not change is not
// written again, so its freshness is told from the last full read of its source and not from when it was written (ADR-0199). A failure only costs the lift.
func (r *Reader) observe(ctx context.Context, f *frame, inc map[string]bool) {
	if r.cfg.Observer == nil || f.readAt != 0 || !(inc[query.IncludeAttributes] || inc[query.IncludeEvidence] || inc[query.IncludeProvenance]) {
		return
	}
	id, err := kernel.ParseID[graph.KGKind](f.target.ID)
	if err != nil {
		return
	}
	if got, err := r.cfg.Observer.ObservedThrough(ctx, id); err == nil {
		f.observed = got
	}
}

// getRow takes the one object the statement found, or refuses: there is none, the identifier names several, or its type is not in this server's model.
func (r *Reader) getRow(res *queryexec.Result, in query.GetInput) ([]any, *typeInfo, error) {
	if len(res.Rows) == 0 {
		return nil, nil, kernel.Errorf(query.CodeObjectNotFound, "no object %s", in.ObjectID)
	}
	row := res.Rows[0]
	switch n := whole(row[0]); {
	case n == 0 || row[1] == nil:
		return nil, nil, kernel.Errorf(query.CodeObjectNotFound, "no object %s", in.ObjectID)
	case n > 1:
		return nil, nil, query.InputError("identifier", "%d objects hold that identifier in different scopes; give object_id", n)
	}
	info := r.ix.byView[text(row[3])]
	if info == nil {
		return nil, nil, kernel.Errorf(kernel.CodeUnsupported, "the object is of a type this server's model does not have")
	}
	return row, info, nil
}

// getParts fills the parts of the include list from the row.
func (r *Reader) getParts(f *frame, data *query.GetData, row []any, info *typeInfo, inc map[string]bool, use *query.Usage) error {
	var err error
	if inc[query.IncludeAttributes] || inc[query.IncludeEvidence] || inc[query.IncludeProvenance] {
		attrs, refs, err := r.attributes(f, info, row[5], use, nil)
		if err != nil {
			return err
		}
		if inc[query.IncludeAttributes] {
			data.Attributes = attrs
		}
		if inc[query.IncludeEvidence] {
			data.Evidence = r.objectEvidence(attrs)
		}
		if inc[query.IncludeProvenance] {
			data.ProvenanceRefs = refs
		}
	}
	if inc[query.IncludeIdentifiers] {
		if data.Identifiers, err = r.identifiers(row[6]); err != nil {
			return err
		}
	}
	if inc[query.IncludeLinkCounts] {
		if data.LinkCounts, err = r.linkCounts(row[7]); err != nil {
			return err
		}
	}
	return nil
}

func parseInclude(names []string) (map[string]bool, error) {
	inc := map[string]bool{}
	for _, n := range names {
		switch n {
		case query.IncludeAttributes, query.IncludeIdentifiers, query.IncludeLinkCounts, query.IncludeEvidence, query.IncludeProvenance:
			inc[n] = true
		default:
			return nil, kernel.Errorf(query.CodeIncludeUnknown, "cannot include %q", n)
		}
	}
	if len(inc) == 0 {
		inc[query.IncludeAttributes] = true
	}
	return inc, nil
}

// getSQL is the statement of a get: how many objects the question names (an identifier may name more than one, in different scopes), and for the one the
// parts of the include list. It is one statement, so the parts are of one state of the KG.
func (r *Reader) getSQL(f *frame, in query.GetInput, scheme model.IdentifierScheme, inc map[string]bool, b *binder) string {
	var pick string
	if in.Identifier != nil {
		pick = "SELECT DISTINCT o.id FROM identifier i JOIN object o ON o.id = i.id WHERE i.scheme = " + b.bind(scheme.ID.String(), "text") + " AND i.value = " +
			b.bind(query.TidyIdentifier(scheme, in.Identifier.Value), "text")
	} else {
		pick = "SELECT o.id FROM object o WHERE o.ref = " + b.bind(in.ObjectID, "text")
	}
	detail, idents, links, valid := r.getColumns(f, inc, "o.id")
	return "WITH t AS (" + pick + "), c AS (SELECT count(*)::bigint AS n FROM t)\n" +
		"SELECT c.n, o.id, o.ref, o.type, o.name, " + detail + " AS detail, " + idents + " AS idents, " + links + " AS links, " + valid + " AS valid\n" +
		"FROM c LEFT JOIN object o ON c.n = 1 AND o.id = (SELECT id FROM t)"
}

// getColumns are the expressions of the parts of an object the include list names, for the object of the id expression: its detail, its identifiers, the counts of
// its links and the change number it became what it is at; NULL for a part that is not asked.
func (r *Reader) getColumns(f *frame, inc map[string]bool, id string) (detail, idents, links, valid string) {
	detail, idents, links = "NULL::jsonb", "NULL::jsonb", "NULL::jsonb"
	if inc[query.IncludeAttributes] || inc[query.IncludeEvidence] || inc[query.IncludeProvenance] {
		detail = "object_detail(" + id + ")"
	}
	if inc[query.IncludeIdentifiers] {
		idents = "(SELECT COALESCE(jsonb_agg(jsonb_build_object('scheme', i.scheme, 'value', i.value, 'scope', i.scope)), '[]'::jsonb) FROM identifier i WHERE i.id = " + id + ")"
	}
	if inc[query.IncludeLinkCounts] {
		cond := ""
		if f.c.View == query.ViewAsDesigned {
			cond = " AND " + designedBasis("basis")
		}
		links = "(SELECT COALESCE(jsonb_agg(jsonb_build_object('t', x.type, 'd', x.d, 'n', x.n)), '[]'::jsonb) FROM (" +
			"SELECT type, 'out' AS d, count(*) AS n FROM link WHERE src = " + id + cond + " GROUP BY type UNION ALL " +
			"SELECT type, 'in', count(*) FROM link WHERE dst = " + id + cond + " GROUP BY type) x)"
	}
	valid = "(SELECT max(c.change_seq) FROM change c WHERE c.entity = 'object' AND c.entity_id = " + id + " AND c.change IN ('added', 'changed'))"
	return detail, idents, links, valid
}

// BatchGet is the read of many objects by their ids, each as get gives it, in one statement: the objects of the ids that exist and that the grade and the rows of
// the caller let it read, in the order of the ids asked; the rest are not found (an object that is hidden looks like one that is not there).
func (r *Reader) BatchGet(ctx context.Context, who kgread.Who, in query.BatchGetInput) (query.Answer[query.BatchGetData], error) {
	var zero query.Answer[query.BatchGetData]
	ids, err := query.CheckBatchGet(in)
	if err != nil {
		return zero, err
	}
	inc, err := parseInclude(in.Include)
	if err != nil {
		return zero, err
	}
	f, err := r.begin(ctx, who, in.Common)
	if err != nil {
		return zero, err
	}
	b := &binder{}
	detail, idents, links, valid := r.getColumns(f, inc, "o.id")
	sql := "SELECT 1::bigint AS n, o.id, o.ref, o.type, o.name, " + detail + " AS detail, " + idents + " AS idents, " + links + " AS links, " + valid + " AS valid FROM object o WHERE o.ref IN " +
		b.in(ids) + " ORDER BY o.ref"
	res, err := r.run(ctx, f, sql, b.args, 0)
	if err != nil {
		return zero, err
	}
	r.observe(ctx, f, inc)
	rows := map[string][]any{}
	for _, row := range res.Rows {
		rows[text(row[2])] = row
	}
	use := query.NewUsage(r.cfg.Clock.Now())
	data := query.BatchGetData{Items: []query.GetData{}, NotFound: []string{}}
	for _, id := range ids {
		row, ok := rows[id]
		var info *typeInfo
		if ok {
			info = r.ix.byView[text(row[3])]
		}
		if !ok || info == nil {
			data.NotFound = append(data.NotFound, id)
			continue
		}
		one := query.GetData{Object: query.ObjectRef{ObjectID: text(row[2]), ObjectType: r.ix.typeOfView(text(row[3])), DisplayName: text(row[4])}, Valid: query.Valid{FromChangeSeq: whole(row[8])}}
		if err := r.getParts(f, &one, row, info, inc, use); err != nil {
			return zero, err
		}
		data.Items = append(data.Items, one)
	}
	rc := query.ResultComplete{Total: len(data.Items), Returned: len(data.Items)}
	return query.Answer[query.BatchGetData]{Meta: r.envelope(f, res, rc, use), Data: data}, nil
}

// document reads a value the database gave as the text of JSON, keeping the numbers as they are written.
func document(v any, into any) error {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(s)))
	dec.UseNumber()
	return dec.Decode(into)
}

// attribute is one entry of the detail of an object: the value, and what is said of it.
type attribute struct {
	V json.RawMessage `json:"v"`
	G string          `json:"g"`
	B string          `json:"b"`
	T string          `json:"t"`
	R string          `json:"r"`
}

// attributes makes the attributes of an object from its detail: in the order of the numbers of the properties, the versioned ones first and then those that
// are volatile, as a snapshot of the KG gave them. An attribute the model does not know is passed over (the model is older than the row).
func (r *Reader) attributes(f *frame, info *typeInfo, raw any, use *query.Usage, only map[string]bool) ([]query.AttributeValue, []string, error) {
	var detail struct {
		Attributes map[string]attribute `json:"attributes"`
	}
	if err := document(raw, &detail); err != nil {
		return nil, nil, kernel.Wrap(kernel.CodeInternal, err, "the detail of an object does not parse")
	}
	list, refs := r.attributeEntries(f, info, detail.Attributes, only)
	out := r.attributeValues(f, list, use)
	var sorted []string
	for ref := range refs {
		sorted = append(sorted, ref)
	}
	sort.Strings(sorted)
	return out, sorted, nil
}

// attributeEntry is an attribute of the detail with the property of the model it is of.
type attributeEntry struct {
	prop model.Property
	a    attribute
}

// attributeEntries picks the attributes the model knows (and, in the view as designed, those whose basis is a configured or declared one) in the order of the
// numbers of the properties, the versioned ones first, and the references of their sources.
func (r *Reader) attributeEntries(f *frame, info *typeInfo, attrs map[string]attribute, only map[string]bool) ([]attributeEntry, map[string]bool) {
	var list []attributeEntry
	refs := map[string]bool{}
	for name, a := range attrs {
		prop, known := info.byName[name]
		if !known || prop.Name != name || only != nil && !only[name] {
			continue
		}
		if f.c.View == query.ViewAsDesigned && a.B != string(model.BasisConfigured) && a.B != string(model.BasisDeclared) {
			continue
		}
		list = append(list, attributeEntry{prop, a})
		if a.R != "" {
			refs[a.R] = true
		}
	}
	sort.Slice(list, func(i, j int) bool {
		vi, vj := list[i].prop.EffectiveHistory() == model.HistoryVolatile, list[j].prop.EffectiveHistory() == model.HistoryVolatile
		if vi != vj {
			return !vi
		}
		return list[i].prop.AttrNo < list[j].prop.AttrNo
	})
	return list, refs
}

// attributeValues makes the values of the answer from the entries; a value older than the staleness the question allows is said to be stale and has no value.
func (r *Reader) attributeValues(f *frame, list []attributeEntry, use *query.Usage) []query.AttributeValue {
	out := make([]query.AttributeValue, 0, len(list))
	for _, e := range list {
		av := query.AttributeValue{Name: e.prop.Name, Unit: e.prop.Unit, Grade: e.a.G, Basis: e.a.B, SeenAt: e.a.T, SourceRef: e.a.R,
			Volatile: e.prop.EffectiveHistory() == model.HistoryVolatile, Deprecated: e.prop.IsDeprecated()}
		obs, now := query.ObservedAt(f.observed, e.a.T, e.a.R), r.cfg.Clock.Now()
		if f.c.MaxStaleness > 0 && !obs.IsZero() && now.Sub(obs) > f.c.MaxStaleness {
			av.Stale = true
			out = append(out, av)
			continue
		}
		fresh := query.FreshOf(e.prop, obs, now)
		av.Freshness = &fresh
		if len(e.a.V) > 0 && string(e.a.V) != "null" {
			av.Value = r.shown(e.prop, e.a.V)
		}
		use.Add(model.Grade(e.a.G), model.Basis(e.a.B), e.a.T, e.a.R)
		use.AddFresh(fresh.State)
		out = append(out, av)
	}
	return out
}

// shown is the value as the snapshots gave it: the number of a volatile value, which the view has as a number, is told as the text of the decimal when it is not
// a whole number, as a quantity or a number of any other value is.
func (r *Reader) shown(p model.Property, v []byte) json.RawMessage {
	k := r.ix.kind(p)
	if p.EffectiveHistory() != model.HistoryVolatile || (k != model.BaseQuantity && k != model.BaseNumber) {
		return json.RawMessage(v)
	}
	if _, err := strconv.ParseInt(string(v), 10, 64); err == nil || len(v) == 0 || v[0] == '"' {
		return json.RawMessage(v)
	}
	return json.RawMessage(strconv.Quote(string(v)))
}

// objectEvidence sums up the grades and the worst freshness of the attributes of an object.
func (r *Reader) objectEvidence(attrs []query.AttributeValue) *query.ObjectEvidence {
	u := query.NewUsage(r.cfg.Clock.Now())
	var worst *query.WorstFreshness
	for _, a := range attrs {
		if a.Masked || a.Stale {
			continue
		}
		u.Add(model.Grade(a.Grade), model.Basis(a.Basis), a.SeenAt, a.SourceRef)
		t, err := time.Parse(time.RFC3339, a.SeenAt)
		if err != nil {
			continue
		}
		age := int64(r.cfg.Clock.Now().Sub(t) / time.Second)
		if worst == nil || age > worst.OldestAgeSeconds {
			worst = &query.WorstFreshness{AttributeName: a.Name, SourceRef: a.SourceRef, OldestAgeSeconds: age}
		}
	}
	ev := u.Evidence()
	return &query.ObjectEvidence{MinGrade: ev.MinGrade, Counts: ev.Counts, WorstFreshness: worst}
}

// identifiers are the identifiers an object holds, by scheme and value.
func (r *Reader) identifiers(raw any) ([]query.IdentifierItem, error) {
	var recs []struct{ Scheme, Value, Scope string }
	if err := document(raw, &recs); err != nil {
		return nil, kernel.Wrap(kernel.CodeInternal, err, "the identifiers of an object do not parse")
	}
	out := []query.IdentifierItem{}
	for _, rec := range recs {
		name := rec.Scheme
		for _, s := range r.reg.IdentifierSchemes() {
			if s.ID.String() == rec.Scheme {
				name = s.Name
			}
		}
		out = append(out, query.IdentifierItem{Scheme: name, Value: rec.Value, Scope: rec.Scope})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scheme != out[j].Scheme {
			return out[i].Scheme < out[j].Scheme
		}
		return out[i].Value < out[j].Value
	})
	return out, nil
}

// linkCounts are the number of links of an object by type and direction.
func (r *Reader) linkCounts(raw any) (*query.LinkCounts, error) {
	var recs []struct {
		T string
		D string
		N int
	}
	if err := document(raw, &recs); err != nil {
		return nil, kernel.Wrap(kernel.CodeInternal, err, "the link counts of an object do not parse")
	}
	lc := &query.LinkCounts{Groups: []query.LinkCountGroup{}}
	for _, rec := range recs {
		lc.Groups = append(lc.Groups, query.LinkCountGroup{LinkType: r.ix.linkName(rec.T), Direction: rec.D, Count: rec.N})
		if rec.D == "out" {
			lc.Out += rec.N
		} else {
			lc.In += rec.N
		}
	}
	sort.Slice(lc.Groups, func(i, j int) bool {
		if lc.Groups[i].LinkType != lc.Groups[j].LinkType {
			return lc.Groups[i].LinkType < lc.Groups[j].LinkType
		}
		return lc.Groups[i].Direction < lc.Groups[j].Direction
	})
	return lc, nil
}
