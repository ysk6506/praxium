package kgsql

import (
	"context"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The statement of the walk as it was before ADR-0215 (a hash join of the view of the objects at each step), kept as the oracle of the property test and as the
// "before" of the measurement: the new statement must give its answer, row for row.

// oldNeighbors is Neighbors with the old statement.
func (r *Reader) oldNeighbors(ctx context.Context, who kgread.Who, in query.NeighborsInput) (query.Answer[query.NeighborsData], error) {
	var zero query.Answer[query.NeighborsData]
	w, err := r.planWalk(in)
	if err != nil {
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
	res, err := r.run(ctx, f, r.oldWalkSQL(f, in, w, b), b.args, 0)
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
			next := query.Cursor{Gen: res.Generation, Query: fp, Step: items[len(items)-1].Step, After: keys[f.c.Limit-1]}.Encode()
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

// oldWalkSQL is the statement of the walk: the start, the links of each step from the objects the step before reached, the groups over all of them and the page. It is
// one statement, so the whole walk is of one state of the KG.
func (r *Reader) oldWalkSQL(f *frame, in query.NeighborsInput, w *walk, b *binder) string {
	var sb strings.Builder
	sb.WriteString("WITH start AS (SELECT o.id, o.ref, o.type, o.name FROM object o WHERE o.ref = " + b.bind(in.ObjectID, "text") + "),\n")
	// NOT MATERIALIZED: the steps read the edges from the objects they reach, so each use is cut to those objects before it reads the links (an index on the end it is
	// left from). A materialized union would read every link of the KG, and in a scoped set judge both ends of each one, for a walk of a few objects.
	sb.WriteString("edge AS NOT MATERIALIZED (" + oldEdgeSQL(f, w, b) + "),\n")
	prev := oldWalkSteps(&sb, w.steps)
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
	sb.WriteString(oldWalkResult(f, b))
	return sb.String()
}

// oldEdgeSQL is the union of the links the walk may follow, each as it is seen from the end it is left from (out) or reached from (in).
func oldEdgeSQL(f *frame, w *walk, b *binder) string {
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

// oldWalkSteps writes the links of each step (e1, e2, ...), each from the objects the step before reached and not seen in an earlier one, and gives their names.
func oldWalkSteps(sb *strings.Builder, steps int) []string {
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

// oldWalkResult is the last part of the statement of the walk: the start, the groups and, with the shape items, the page after the cursor.
func oldWalkResult(f *frame, b *binder) string {
	var sb strings.Builder
	sb.WriteString("SELECT 's' AS k, 0 AS step, NULL::text AS lt, NULL::text AS dir, type AS ptype, NULL::bigint AS n, NULL::text AS src_ref, NULL::text AS dst_ref, ref AS peer_ref, name AS peer_name, " +
		"NULL::text AS grade, NULL::text AS basis, NULL::text AS via_ref FROM start\n")
	sb.WriteString("UNION ALL SELECT 'g', 0, lt, dir, peer_type, count(*)::bigint, NULL, NULL, NULL, NULL, NULL, NULL, NULL FROM shown GROUP BY lt, dir, peer_type\n")
	if f.c.Shape == query.ShapeItems {
		after := ""
		if f.cur != nil {
			parts := strings.SplitN(f.cur.After, "\x1f", 3)
			if len(parts) == 3 {
				after = " WHERE (step, lt, src_ref, dst_ref) > (" + b.bind(f.cur.Step, "int") + ", " + b.bind(parts[0], "text") + ", " + b.bind(parts[1], "text") + ", " + b.bind(parts[2], "text") + ")"
			}
		}
		sb.WriteString("UNION ALL (SELECT 'i', step, lt, dir, peer_type, NULL::bigint, src_ref, dst_ref, peer_ref, peer_name, grade, basis, CASE WHEN step > 1 THEN frm_ref END FROM shown" + after +
			" ORDER BY step, lt, src_ref, dst_ref LIMIT " + b.bind(f.c.Limit+1, "bigint") + ")\n")
	}
	sb.WriteString("ORDER BY k, step, lt, src_ref, dst_ref")
	return sb.String()
}
