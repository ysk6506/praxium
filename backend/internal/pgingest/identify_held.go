package pgingest

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The two values of a strong key that one object holds through a decision of same (ADR-0266 decision 2.4). The values that differ are compared between two objects before
// they are one (identify_report.go), which says nothing of records that were never two objects in the KG: a KG made anew, or a record that comes after the decision. So
// once what the run computed is applied, the objects the records of the decisions of same stand under are looked at: the keys of all their records that lead to them, by
// the strong key of the model. It is told once for each object, whatever ids the rows name and however many of them lead to it, and it is told again by every run, so
// that it goes when the values do.

// heldSQL gives, for each object with two values of a strong key that the sides of the rows of same reach: the object, the key, and the rows (by their number) that reach
// it. A side is the id of its object ($1, $2), its representative records ($3, $4) and the keys the row keeps of it ($5 to $7), each with the number of its row; the
// records these find stand under the objects looked at. $8 to $11 are the strong keys of the feeds: the source, the feed, the place of the key in the feed and in the
// model. A key no line of the index gives the object (a disputed one) is no value of it.
const heldSQL = "WITH side AS (SELECT u.n, u.ref FROM unnest($1::text::int[], $2::text::text[]) u(n, ref)), " +
	"hit AS (SELECT side.n, h.src_no, h.dataset_no, h.key, h.feed_no FROM side CROSS JOIN LATERAL (SELECT y.src_no, y.dataset_no, y.key, y.feed_no FROM {rkey} y " +
	"WHERE y.cand_ref = side.ref OFFSET 0) h " +
	"UNION SELECT u.n, h.src_no, h.dataset_no, h.key, h.feed_no FROM unnest($3::text::int[], $4::text::bytea[]) u(n, hash) CROSS JOIN LATERAL " +
	"(SELECT y.src_no, y.dataset_no, y.key, y.feed_no FROM {rkey} y WHERE y.rec_hash = u.hash OFFSET 0) h " +
	"UNION SELECT u.n, h.src_no, h.dataset_no, h.key, h.feed_no FROM unnest($5::text::int[], $6::text::smallint[], $7::text::bytea[]) u(n, typ, sig) CROSS JOIN LATERAL " +
	"(SELECT y.src_no, y.dataset_no, y.key, y.feed_no FROM {rkey} y WHERE y.type_no = u.typ AND y.ctx_no = 0 AND y.sig_hash = u.sig OFFSET 0) h), " +
	"stand AS MATERIALIZED (SELECT hit.n, f.target_no AS obj_no FROM hit CROSS JOIN LATERAL (SELECT x.target_no FROM {rref} x WHERE x.src_no = hit.src_no " +
	"AND x.dataset_no = hit.dataset_no AND x.key = hit.key AND x.role = {IDENT} AND x.def_no = hit.feed_no OFFSET 0) f " +
	"UNION SELECT side.n, o.obj_no FROM side JOIN {obj} o ON o.ref = side.ref), " +
	"held AS MATERIALIZED (SELECT o.obj_no, o.ref, k.type_no, s.model_ord FROM (SELECT DISTINCT obj_no FROM stand) d " +
	"JOIN {obj} o ON o.obj_no = d.obj_no AND o.retired_seq IS NULL " +
	"CROSS JOIN LATERAL (SELECT f.src_no, f.dataset_no, f.key, f.def_no FROM {rref} f WHERE f.target_no = o.obj_no AND f.role = {IDENT} OFFSET 0) f " +
	"CROSS JOIN LATERAL (SELECT x.type_no, x.ctx_no, x.sig_hash, x.key_ord FROM {rkey} x WHERE x.src_no = f.src_no AND x.dataset_no = f.dataset_no AND x.key = f.key " +
	"AND x.feed_no = f.def_no OFFSET 0) k " +
	"JOIN unnest($8::text::bigint[], $9::text::int[], $10::text::smallint[], $11::text::int[]) s(src_no, feed_no, key_ord, model_ord) " +
	"ON s.src_no = f.src_no AND s.feed_no = f.def_no AND s.key_ord = k.key_ord " +
	"WHERE (SELECT true FROM {okey} i WHERE i.type_no = k.type_no AND i.ctx_no = k.ctx_no AND i.sig_hash = k.sig_hash AND i.obj_no = o.obj_no LIMIT 1) " +
	"GROUP BY o.obj_no, o.ref, k.type_no, s.model_ord HAVING count(DISTINCT (k.ctx_no, k.sig_hash)) > 1) " +
	"SELECT held.ref, held.type_no, held.model_ord, stand.n FROM held JOIN stand ON stand.obj_no = held.obj_no " +
	"GROUP BY 1, 2, 3, 4 ORDER BY held.ref COLLATE \"C\", 2, 3, 4"

// toldSQL are the values that the results tell differed when two objects became one, with the pair and the row they are told under.
const toldSQL = "SELECT d.obj_a, d.obj_b, d.row_hash, p->>'location' FROM dup_result d CROSS JOIN LATERAL jsonb_array_elements(d.problems) p " +
	"WHERE d.kg_id = $1 AND p->>'kind' = 'merge_value_differs' AND p->'held' IS NULL"

// heldKey is an object with two values of a strong key, by the name of the key.
type heldKey struct{ ref, name string }

// heldDiffers are the strong keys with two values on the objects that the decisions of same are about, each once for its object and under one of the rows that reach it.
// A key of which a property is told already to have differed, by the comparison of two objects of one of those rows, is not told again.
func heldDiffers(ctx context.Context, tx *sql.Tx, kg string, st identState, against, frozen map[[2]string]bool, q func(string) string) ([]identDiffer, error) {
	rows := heldRows(st, against, frozen)
	strong := st.strongKeys()
	if len(rows) == 0 || len(strong[0]) == 0 {
		return nil, nil
	}
	keys, reached, err := heldReached(ctx, tx, st, q(heldSQL), append(sideArrays(rows), textArray(strong[0]), textArray(strong[1]), textArray(strong[2]), textArray(strong[3])))
	if err != nil || len(keys) == 0 {
		return nil, err
	}
	told, err := toldDiffers(ctx, tx, kg, st)
	if err != nil {
		return nil, err
	}
	var out []identDiffer
	seen := map[identDiffer]bool{}
	for _, k := range keys {
		pair, ok := heldPair(k, reached[k], rows, told)
		d := identDiffer{Pair: pair, Property: k.name, Held: true}
		if ok && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out, nil
}

// heldRows are the rows of same that a result is written for as applied, each pair once, in the order of the pairs.
func heldRows(st identState, against, frozen map[[2]string]bool) []identRow {
	var out []identRow
	seen := map[[2]string]bool{}
	for _, row := range st.Decisions {
		pair := pairOfRow(row)
		if !row.Same || row.Hash == "" || seen[pair] || against[pair] || frozen[pair] {
			continue
		}
		seen[pair] = true
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b identRow) int {
		x, y := pairOfRow(a), pairOfRow(b)
		return slices.Compare(x[:], y[:])
	})
	return out
}

// strongKeys are the strong keys of the feeds as the arrays of their sources, feeds, places in the feed and places in the model.
func (st *identState) strongKeys() (out [4][]string) {
	for _, f := range st.Feeds {
		for _, k := range f.Keys {
			if k.Strong {
				out[0], out[1] = append(out[0], strconv.FormatInt(f.SrcNo, 10)), append(out[1], strconv.Itoa(f.Feed))
				out[2], out[3] = append(out[2], strconv.Itoa(k.Ord)), append(out[3], strconv.Itoa(k.ModelOrd))
			}
		}
	}
	return out
}

// sideArrays are the sides of the rows as the first seven arrays of heldSQL.
func sideArrays(rows []identRow) []any {
	var a [7][]string
	for i, row := range rows {
		n := strconv.Itoa(i)
		for _, side := range row.Sides {
			a[0], a[1] = append(a[0], n), append(a[1], side.Object)
			for _, p := range side.Records {
				a[2], a[3] = append(a[2], n), append(a[3], `\x`+p.Hash)
			}
			for _, k := range side.Keys {
				a[4], a[5], a[6] = append(a[4], n), append(a[5], strconv.Itoa(row.Type)), append(a[6], `\x`+k)
			}
		}
	}
	out := make([]any, len(a))
	for i := range a {
		out[i] = textArray(a[i])
	}
	return out
}

// heldReached reads heldSQL: the keys in their order, and the numbers of the rows that reach the object of each.
func heldReached(ctx context.Context, tx *sql.Tx, st identState, query string, args []any) ([]heldKey, map[heldKey][]int, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, dbErr(err, "find the two values of a strong key of one object")
	}
	defer func() { _ = rows.Close() }()
	var keys []heldKey
	reached := map[heldKey][]int{}
	for rows.Next() {
		var ref string
		var typ, model, n int
		if err := rows.Scan(&ref, &typ, &model, &n); err != nil {
			return nil, nil, dbErr(err, "read the two values of a strong key of one object")
		}
		k := heldKey{ref: ref, name: st.PropertyNames[strconv.Itoa(typ)+".k"+strconv.Itoa(model)]}
		if k.name == "" {
			continue
		}
		if _, ok := reached[k]; !ok {
			keys = append(keys, k)
		}
		reached[k] = append(reached[k], n)
	}
	return keys, reached, dbErr(rows.Err(), "find the two values of a strong key of one object")
}

// toldDiffers are the properties that are told to have differed, by pair: by the result that is kept under the same row, and by this run.
func toldDiffers(ctx context.Context, tx *sql.Tx, kg string, st identState) (map[[2]string][]string, error) {
	hashes := map[[2]string]string{}
	for _, row := range st.Decisions {
		hashes[pairOfRow(row)] = row.Hash
	}
	out := map[[2]string][]string{}
	for _, d := range st.Differs {
		out[d.Pair] = append(out[d.Pair], d.Property)
	}
	rows, err := tx.QueryContext(ctx, toldSQL, kg)
	if err != nil {
		return nil, dbErr(err, "read the results of the decisions")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pair [2]string
		var hash, property string
		if err := rows.Scan(&pair[0], &pair[1], &hash, &property); err != nil {
			return nil, dbErr(err, "read the result of a decision")
		}
		if hashes[pair] == hash {
			out[pair] = append(out[pair], property)
		}
	}
	return out, dbErr(rows.Err(), "read the results of the decisions")
}

// heldPair is the pair a key of an object is told under: of the rows that reach the object, the first that names it, else the first. It is not told when a property of
// the key is told of one of them already.
func heldPair(k heldKey, reached []int, rows []identRow, told map[[2]string][]string) ([2]string, bool) {
	properties := strings.Split(k.name, "+")
	var at [2]string
	for i, n := range reached {
		pair := pairOfRow(rows[n])
		if slices.ContainsFunc(told[pair], func(p string) bool { return slices.Contains(properties, p) }) {
			return at, false
		}
		if i == 0 || (pair[0] == k.ref || pair[1] == k.ref) && at[0] != k.ref && at[1] != k.ref {
			at = pair
		}
	}
	return at, true
}

// heldNames are the names of the tables heldSQL reads besides those of the other results.
func (r *stlRun) heldNames() []string {
	return []string{"{rkey}", r.t(pgschema.TableRecordKey), "{okey}", r.t(pgschema.TableObjectKey)}
}
