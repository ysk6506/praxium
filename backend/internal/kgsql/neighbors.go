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
	"github.com/ysk6506/praxium/backend/internal/query"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// walk is what a neighbors asks, in the terms of the model.
type walk struct {
	steps int
	dir   string
	// linkViews are the names of the views of the link types the walk may follow: nil is every link type.
	linkViews []string
	// peers are the model names of the types the far end may be: nil is every type.
	peers []string
}

// Neighbors is the read of the links around an object, up to MaxSteps links away: the groups of them first, and with the shape items the page of the links after
// the cursor, in the order of the step, the link type and the ends. A link is told once, from the end the walk reached first (the end with the smaller number
// when two ends were reached at the same step).
func (r *Reader) Neighbors(ctx context.Context, who kgread.Who, in query.NeighborsInput) (query.Answer[query.NeighborsData], error) {
	var zero query.Answer[query.NeighborsData]
	w, err := r.planWalk(in)
	if err != nil {
		return zero, err
	}
	if err := query.CheckNeighborSort(in.Sort); err != nil {
		return zero, err
	}
	fp := query.Fingerprint("neighbors", in.ObjectID, strs(in.LinkTypes), strs(in.Meanings), in.Direction, w.steps, strs(in.PeerTypes), in.View, in.KGVersionID, seqPart(in.ChangeSeq), in.Shape,
		query.SortParts(in.Sort))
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
	res, err := r.run(ctx, f, r.walkSQL(f, in, w, b), b.args, 0)
	if err != nil {
		return zero, err
	}
	use := query.NewUsage(r.cfg.Clock.Now())
	data, items, keys, err := r.readWalk(res, in)
	if err != nil {
		return zero, err
	}
	rc := query.ResultComplete{}
	for _, g := range data.Groups {
		rc.Total += g.Count
	}
	if f.c.Shape == query.ShapeItems {
		if len(items) > f.c.Limit {
			items = items[:f.c.Limit]
			reason := "limit"
			rc.Truncated, rc.Reason = true, &reason
			last := items[len(items)-1]
			cur := query.Cursor{Gen: res.Generation, Query: fp, Step: last.Step, After: keys[f.c.Limit-1]}
			for _, k := range in.Sort {
				cur.Vals = append(cur.Vals, neighborKeyText(last, k.Field))
			}
			next := cur.Encode()
			rc.NextCursor = &next
		}
		if items == nil {
			items = []query.NeighborItem{}
		}
		data.Items = items
		rc.Returned = len(items)
		for _, it := range items {
			use.Add(model.Grade(it.Grade), model.Basis(it.Basis), "", "")
		}
	}
	return query.Answer[query.NeighborsData]{Meta: r.envelope(f, res, rc, use), Data: data}, nil
}

// readWalk takes the start, the groups and the items (with the key each can be continued after) out of the rows of the statement of the walk.
func (r *Reader) readWalk(res *queryexec.Result, in query.NeighborsInput) (query.NeighborsData, []query.NeighborItem, []string, error) {
	data := query.NeighborsData{Groups: []query.NeighborGroup{}}
	var items []query.NeighborItem
	var keys []string
	found := false
	for _, row := range res.Rows {
		switch text(row[0]) {
		case "s":
			found = true
			data.Object = query.ObjectRef{ObjectID: text(row[8]), ObjectType: r.ix.typeOfView(text(row[4])), DisplayName: text(row[9])}
		case "g":
			lt := r.ix.links[text(row[2])]
			data.Groups = append(data.Groups, query.NeighborGroup{LinkType: lt.Name, Meaning: string(lt.Meaning), Direction: text(row[3]), PeerType: r.ix.typeOfView(text(row[4])),
				Count: int(whole(row[5]))})
		default:
			items = append(items, r.neighborItem(row))
			keys = append(keys, text(row[2])+"\x1f"+text(row[6])+"\x1f"+text(row[7]))
		}
	}
	if !found {
		return data, nil, nil, kernel.Errorf(query.CodeObjectNotFound, "no object %s", in.ObjectID)
	}
	sort.Slice(data.Groups, func(i, j int) bool {
		a, c := data.Groups[i], data.Groups[j]
		switch {
		case a.LinkType != c.LinkType:
			return a.LinkType < c.LinkType
		case a.Direction != c.Direction:
			return a.Direction < c.Direction
		}
		return a.PeerType < c.PeerType
	})
	return data, items, keys, nil
}

func strs(in []string) []any {
	out := []any{}
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

func (r *Reader) planWalk(in query.NeighborsInput) (*walk, error) {
	w := &walk{steps: in.MaxSteps, dir: in.Direction}
	if w.steps == 0 {
		w.steps = query.DefaultMaxSteps
	}
	if w.steps < 1 || w.steps > query.MaxSteps {
		return nil, query.InputError("max_steps", "max_steps %d is outside 1 to %d", w.steps, query.MaxSteps)
	}
	switch w.dir {
	case "":
		w.dir = query.DirBoth
	case query.DirBoth, query.DirOut, query.DirIn:
	default:
		return nil, query.InputError("direction", "direction %q is not out, in or both", in.Direction)
	}
	named, err := r.namedLinkViews(in)
	if err != nil {
		return nil, err
	}
	if named != nil {
		w.linkViews = keys(named)
		if len(w.linkViews) == 0 {
			w.linkViews = []string{}
		}
	}
	if len(in.PeerTypes) > 0 {
		peers, err := r.peerViews(in.PeerTypes)
		if err != nil {
			return nil, err
		}
		w.peers = peers
	}
	return w, nil
}

// peerViews are the views of the types the input names for the far end of a link and of the types below them.
func (r *Reader) peerViews(names []string) ([]string, error) {
	set := map[string]bool{}
	for _, n := range names {
		root, ok := r.ix.byName[n]
		if !ok {
			return nil, query.InputError("peer_types", "no object type %q", n)
		}
		for _, t := range r.ix.all {
			if t.ancestors[root.typ.ID] {
				set[t.view] = true
			}
		}
	}
	return keys(set), nil
}

// namedLinkViews is the set of views of the link types the input names, narrowed by the meanings it asks for; nil when it names neither.
func (r *Reader) namedLinkViews(in query.NeighborsInput) (map[string]bool, error) {
	var named map[string]bool
	for _, n := range in.LinkTypes {
		lt, ok := r.reg.LinkTypeByName(n)
		if !ok {
			return nil, query.InputError("link_types", "no link type %q", n)
		}
		named = orSet(named)
		named[r.ix.linkView[lt.Name]] = true
	}
	if len(in.Meanings) == 0 {
		return named, nil
	}
	known := map[string]bool{}
	for _, m := range model.Meanings() {
		known[string(m)] = true
	}
	want := map[string]bool{}
	for _, m := range in.Meanings {
		if !known[m] {
			return nil, query.InputError("meanings", "no link meaning %q", m)
		}
		want[m] = true
	}
	meant := map[string]bool{}
	for view, lt := range r.ix.links {
		if want[string(lt.Meaning)] && (named == nil || named[view]) {
			meant[view] = true
		}
	}
	return meant, nil
}

func orSet(m map[string]bool) map[string]bool {
	if m == nil {
		return map[string]bool{}
	}
	return m
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// walkSQL is the statement of the walk: the start, the links of each step from the objects the step before reached, the groups over all of them and the page. It is
// one statement, so the whole walk is of one state of the KG.
func (r *Reader) walkSQL(f *frame, in query.NeighborsInput, w *walk, b *binder) string {
	var sb strings.Builder
	sb.WriteString("WITH start AS (SELECT o.id, o.ref, o.type, o.name FROM object o WHERE o.ref = " + b.bind(in.ObjectID, "text") + "),\n")
	// NOT MATERIALIZED: the steps read the edges from the objects they reach, so each use is cut to those objects before it reads the links (an index on the end it is
	// left from). A materialized union would read every link of the KG, and in a scoped set judge both ends of each one, for a walk of a few objects.
	sb.WriteString("edge AS NOT MATERIALIZED (" + edgeSQL(f, w, b) + "),\n")
	prev := walkSteps(&sb, w.steps)
	sb.WriteString(",\nall_items AS (")
	for i, name := range prev {
		if i > 0 {
			sb.WriteString(" UNION ALL ")
		}
		sb.WriteString("SELECT " + strconv.Itoa(i+1) + " AS step, x.lt, x.dir, x.grade, x.basis, fo.ref AS frm_ref, po.ref AS peer_ref, po.name AS peer_name, po.type AS peer_type, " +
			"CASE x.dir WHEN 'out' THEN fo.ref ELSE po.ref END AS src_ref, CASE x.dir WHEN 'out' THEN po.ref ELSE fo.ref END AS dst_ref " +
			"FROM " + name + " x JOIN object fo ON fo.id = x.frm JOIN object po ON po.id = x.tov")
	}
	sb.WriteString("),\nshown AS (SELECT * FROM all_items")
	if w.peers != nil {
		if len(w.peers) == 0 {
			sb.WriteString(" WHERE false")
		} else {
			sb.WriteString(" WHERE peer_type IN " + b.in(w.peers))
		}
	}
	sb.WriteString(")\n")
	sb.WriteString(r.walkResult(f, b, in.Sort))
	return sb.String()
}

// edgeSQL is the union of the links the walk may follow, each as it is seen from the end it is left from (out) or reached from (in).
func edgeSQL(f *frame, w *walk, b *binder) string {
	var cond []string
	if w.linkViews != nil {
		if len(w.linkViews) == 0 {
			cond = append(cond, "false")
		} else {
			cond = append(cond, "l.type IN "+b.in(w.linkViews))
		}
	}
	if f.c.View == query.ViewAsDesigned {
		cond = append(cond, designedBasis("l.basis"))
	}
	where := ""
	if len(cond) > 0 {
		where = " WHERE " + strings.Join(cond, " AND ")
	}
	var edges []string
	if w.dir != query.DirIn {
		edges = append(edges, "SELECT l.type AS lt, l.src, l.dst, l.src AS frm, l.dst AS tov, 'out' AS dir, l.grade, l.basis FROM link l"+where)
	}
	if w.dir != query.DirOut {
		edges = append(edges, "SELECT l.type AS lt, l.src, l.dst, l.dst AS frm, l.src AS tov, 'in' AS dir, l.grade, l.basis FROM link l"+where)
	}
	return strings.Join(edges, " UNION ALL ")
}

// walkSteps writes the links of each step (e1, e2, ...), each from the objects the step before reached and not seen in an earlier one, and gives their names.
func walkSteps(sb *strings.Builder, steps int) []string {
	peer := " AND EXISTS (SELECT 1 FROM object p WHERE p.id = e.tov)"
	sb.WriteString("e1 AS (SELECT e.* FROM edge e WHERE e.frm = (SELECT id FROM start)" + peer + ")")
	prev := []string{"e1"}
	for step := 2; step <= steps; step++ {
		last := prev[len(prev)-1]
		frontier := "SELECT tov FROM " + last + " WHERE tov <> (SELECT id FROM start)"
		if step > 2 {
			frontier += " AND tov NOT IN (SELECT tov FROM " + strings.Join(prev[:len(prev)-1], " UNION ALL SELECT tov FROM ") + ")"
		}
		var seen []string
		for _, p := range prev {
			seen = append(seen, "NOT EXISTS (SELECT 1 FROM "+p+" x WHERE x.lt = e.lt AND x.src = e.src AND x.dst = e.dst)")
		}
		name := "e" + strconv.Itoa(step)
		sb.WriteString(",\nf" + strconv.Itoa(step-1) + " AS (" + frontier + "),\n")
		sb.WriteString(name + " AS (SELECT DISTINCT ON (e.lt, e.src, e.dst) e.* FROM edge e WHERE e.frm IN (SELECT tov FROM f" + strconv.Itoa(step-1) + ")" + peer + " AND " +
			strings.Join(seen, " AND ") + " ORDER BY e.lt, e.src, e.dst, e.frm)")
		prev = append(prev, name)
	}
	return prev
}

// neighborKeyText is the value of a field of an item as a cursor keeps it.
func neighborKeyText(it query.NeighborItem, field string) *string {
	var v string
	switch field {
	case query.NeighborSortStep:
		v = strconv.Itoa(it.Step)
	case query.NeighborSortLinkType:
		v = it.LinkType
	case query.NeighborSortDirection:
		v = it.Direction
	case query.NeighborSortPeerType:
		v = it.PeerType
	default:
		v = it.PeerDisplayName
	}
	return &v
}

// neighborExpr is the value of a field of an item for a row of the statement.
func (r *Reader) neighborExpr(field string, b *binder) string {
	switch field {
	case query.NeighborSortStep:
		return "step::bigint"
	case query.NeighborSortLinkType:
		return "(" + r.linkNameExpr("lt", b) + `) COLLATE "C"`
	case query.NeighborSortDirection:
		return `dir COLLATE "C"`
	case query.NeighborSortPeerType:
		return "(" + r.typeNameExpr("peer_type", b) + `) COLLATE "C"`
	}
	return `peer_name COLLATE "C"`
}

// walkResult is the last part of the statement of the walk: the start, the groups and, with the shape items, the page after the cursor in the order of the sort
// (the step, the link type and the ends when it has none). The step and the ends are always the last keys, so the order is complete.
func (r *Reader) walkResult(f *frame, b *binder, keys []query.SortKey) string {
	var cols []orderCol
	var exprs, nulls, names []string
	for i, k := range keys {
		name := "s" + strconv.Itoa(i)
		cols = append(cols, orderCol{name: name, class: query.NeighborSortClass(k.Field), integer: k.Field == query.NeighborSortStep, desc: k.Desc})
		exprs = append(exprs, r.neighborExpr(k.Field, b)+" AS "+name)
		nulls = append(nulls, "NULL::"+cols[i].cast())
		names = append(names, name)
	}
	cols = append(cols, orderCol{name: "step", integer: true}, orderCol{name: "lt"}, orderCol{name: "src_ref"}, orderCol{name: "dst_ref"})
	var sb strings.Builder
	source := "shown"
	if len(exprs) > 0 {
		sb.WriteString(",\nsorted AS (SELECT shown.*, " + strings.Join(exprs, ", ") + " FROM shown)\n")
		source = "sorted"
	}
	pad := ""
	if len(nulls) > 0 {
		pad = ", " + strings.Join(nulls, ", ")
	}
	cname := ""
	if len(names) > 0 {
		cname = ", " + strings.Join(names, ", ")
	}
	sb.WriteString("SELECT 's' AS k, 0 AS step, NULL::text AS lt, NULL::text AS dir, type AS ptype, NULL::bigint AS n, NULL::text AS src_ref, NULL::text AS dst_ref, ref AS peer_ref, name AS peer_name, " +
		"NULL::text AS grade, NULL::text AS basis, NULL::text AS via_ref" + padNamed(nulls, names) + " FROM start\n")
	sb.WriteString("UNION ALL SELECT 'g', 0, lt, dir, peer_type, count(*)::bigint, NULL, NULL, NULL, NULL, NULL, NULL, NULL" + pad + " FROM shown GROUP BY lt, dir, peer_type\n")
	if f.c.Shape == query.ShapeItems {
		after := ""
		if f.cur != nil {
			parts := strings.SplitN(f.cur.After, "\x1f", 3)
			vals := []*string(f.cur.Vals)
			if len(parts) == 3 && len(vals) == len(keys) {
				step := strconv.Itoa(f.cur.Step)
				vals = append(append([]*string{}, vals...), &step, &parts[0], &parts[1], &parts[2])
				after = " WHERE " + b.after(cols, vals)
			}
		}
		sb.WriteString("UNION ALL (SELECT 'i', step, lt, dir, peer_type, NULL::bigint, src_ref, dst_ref, peer_ref, peer_name, grade, basis, CASE WHEN step > 1 THEN frm_ref END" + cname + " FROM " + source + after +
			" ORDER BY " + orderBy(cols, true) + " LIMIT " + b.bind(f.c.Limit+1, "bigint") + ")\n")
	}
	sb.WriteString("ORDER BY k, " + orderBy(cols, false))
	return sb.String()
}

// padNamed writes the null columns the start of the walk has for the keys of the sort, each with its name.
func padNamed(nulls, names []string) string {
	out := ""
	for i := range nulls {
		out += ", " + nulls[i] + " AS " + names[i]
	}
	return out
}

// neighborItem makes the item of a row of the page: the link, as the walk reached it, and the object at its far end.
func (r *Reader) neighborItem(row []any) query.NeighborItem {
	lt := r.ix.links[text(row[2])]
	it := query.NeighborItem{
		LinkID: r.linkID(lt, text(row[6]), text(row[7])), LinkType: lt.Name, Meaning: string(lt.Meaning), Direction: text(row[3]), Step: int(whole(row[1])),
		PeerObjectID: text(row[8]), PeerType: r.ix.typeOfView(text(row[4])), PeerDisplayName: text(row[9]), Grade: text(row[10]), Basis: text(row[11]),
	}
	if via := text(row[12]); via != "" {
		it.ViaObjectID = &via
	}
	return it
}

// linkID is the id of a link of the type between two objects: the one the pipeline gives a link with no discriminator, which is every link it makes.
func (r *Reader) linkID(lt model.LinkType, src, dst string) string {
	s, err1 := kernel.ParseID[graph.ObjectKind](src)
	d, err2 := kernel.ParseID[graph.ObjectKind](dst)
	if err1 != nil || err2 != nil {
		return ""
	}
	id, err := graph.NewLinkID(lt.ID, s, d, "")
	if err != nil {
		return ""
	}
	return id.String()
}
