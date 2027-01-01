package pgingest

import (
	"context"
	"database/sql"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The two values of a strong key that one object holds through a decision of same (ADR-0266 decision 2.4). The values that differ are compared between two objects before
// they are one (identify_report.go), which says nothing of a pair that was never two objects in the KG: a KG made anew, or a record that comes after the decision. So once
// what the run computed is applied, the object of a pair of same is looked at itself: the keys of its records that lead to it, by the strong key of the model.

// heldSQL gives, for each pair ($1, $2), the strong keys of which the records of its one object give two values. $3 to $6 are the strong keys of the feeds: the source,
// the feed, the place of the key in the feed and in the model. A key no line of the index gives the object (a disputed one) is no value of it.
const heldSQL = "SELECT u.a, u.b, k.type_no, s.model_ord FROM unnest($1::text::text[], $2::text::text[]) u(a, b) " +
	"JOIN {obj} o ON o.ref = ANY(ARRAY[u.a, u.b]) AND o.retired_seq IS NULL " +
	"CROSS JOIN LATERAL (SELECT f.src_no, f.dataset_no, f.key, f.def_no FROM {rref} f WHERE f.target_no = o.obj_no AND f.role = {IDENT} OFFSET 0) f " +
	"CROSS JOIN LATERAL (SELECT x.type_no, x.ctx_no, x.sig_hash, x.key_ord FROM {rkey} x WHERE x.src_no = f.src_no AND x.dataset_no = f.dataset_no AND x.key = f.key " +
	"AND x.feed_no = f.def_no OFFSET 0) k " +
	"JOIN unnest($3::text::bigint[], $4::text::int[], $5::text::smallint[], $6::text::int[]) s(src_no, feed_no, key_ord, model_ord) " +
	"ON s.src_no = f.src_no AND s.feed_no = f.def_no AND s.key_ord = k.key_ord " +
	"WHERE (SELECT true FROM {okey} i WHERE i.type_no = k.type_no AND i.ctx_no = k.ctx_no AND i.sig_hash = k.sig_hash AND i.obj_no = o.obj_no LIMIT 1) " +
	"GROUP BY u.a, u.b, k.type_no, s.model_ord HAVING count(DISTINCT (k.ctx_no, k.sig_hash)) > 1 ORDER BY 1, 2, 3, 4"

// toldSQL are the pairs whose result tells values that differ already, with the row they were told under.
const toldSQL = "SELECT obj_a, obj_b, row_hash FROM dup_result WHERE kg_id = $1 AND problems @> '[{\"kind\":\"merge_value_differs\"}]'::jsonb"

// heldDiffers are the strong keys with two values on the objects of the pairs of same of which nothing tells a value that differs: neither this run, which compared the
// two objects when they were two, nor the result that is kept under the same row.
func heldDiffers(ctx context.Context, tx *sql.Tx, kg string, st identState, q func(string) string) ([]identDiffer, error) {
	as, bs, err := untoldSame(ctx, tx, kg, st)
	if err != nil || len(as) == 0 {
		return nil, err
	}
	var srcs, feeds, ords, models []string
	for _, f := range st.Feeds {
		for _, k := range f.Keys {
			if k.Strong {
				srcs, feeds = append(srcs, strconv.FormatInt(f.SrcNo, 10)), append(feeds, strconv.Itoa(f.Feed))
				ords, models = append(ords, strconv.Itoa(k.Ord)), append(models, strconv.Itoa(k.ModelOrd))
			}
		}
	}
	rows, err := tx.QueryContext(ctx, q(heldSQL), textArray(as), textArray(bs), textArray(srcs), textArray(feeds), textArray(ords), textArray(models))
	if err != nil {
		return nil, dbErr(err, "find the two values of a strong key of one object")
	}
	defer func() { _ = rows.Close() }()
	var out []identDiffer
	for rows.Next() {
		var a, b string
		var typ, model int
		if err := rows.Scan(&a, &b, &typ, &model); err != nil {
			return nil, dbErr(err, "read the two values of a strong key of one object")
		}
		if name := st.PropertyNames[strconv.Itoa(typ)+".k"+strconv.Itoa(model)]; name != "" {
			out = append(out, identDiffer{Pair: [2]string{a, b}, Property: name})
		}
	}
	return out, dbErr(rows.Err(), "find the two values of a strong key of one object")
}

// untoldSame are the objects of the rows of same of which no value that differs is told, by the run or by the result that is kept.
func untoldSame(ctx context.Context, tx *sql.Tx, kg string, st identState) (as, bs []string, err error) {
	told := map[[3]string]bool{}
	rows, err := tx.QueryContext(ctx, toldSQL, kg)
	if err != nil {
		return nil, nil, dbErr(err, "read the results of the decisions")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k [3]string
		if err := rows.Scan(&k[0], &k[1], &k[2]); err != nil {
			return nil, nil, dbErr(err, "read the result of a decision")
		}
		told[k] = true
	}
	if err := rows.Err(); err != nil {
		return nil, nil, dbErr(err, "read the results of the decisions")
	}
	now := map[[2]string]bool{}
	for _, d := range st.Differs {
		now[d.Pair] = true
	}
	for _, row := range st.Decisions {
		pair := pairOfRow(row)
		if !row.Same || row.Hash == "" || now[pair] || told[[3]string{pair[0], pair[1], row.Hash}] {
			continue
		}
		now[pair] = true
		as, bs = append(as, pair[0]), append(bs, pair[1])
	}
	return as, bs, nil
}

// heldNames are the names of the tables heldSQL reads besides those of the other results.
func (r *stlRun) heldNames() []string {
	return []string{"{rkey}", r.t(pgschema.TableRecordKey), "{okey}", r.t(pgschema.TableObjectKey)}
}
