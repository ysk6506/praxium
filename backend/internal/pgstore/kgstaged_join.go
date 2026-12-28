package pgstore

import (
	"encoding/hex"

	"github.com/lib/pq"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// A run that binds the two keys a decision of same joins to one object records the merge that stands for, in the transaction of the chunk that binds the key (graph.KeyJoin,
// ADR-0265): there is no time at which the two are one object and nothing says so.

// joins records the merges of the decisions whose keys this chunk brought together: both lines stand under one object and at least one of them was bound by this chunk.
func (c *stagedChunk) joins() {
	if c.err != nil || len(c.ap.Joins) == 0 {
		return
	}
	var types []int64
	var as, bs []string
	for _, j := range c.ap.Joins {
		types, as, bs = append(types, int64(j.TypeNo)), append(as, hex.EncodeToString(j.A[:])), append(bs, hex.EncodeToString(j.B[:]))
	}
	rows, err := c.tx.QueryContext(c.ctx, c.q(`SELECT u.ord, o.ref FROM unnest($1::bigint[], $2::text[], $3::text[]) WITH ORDINALITY AS u(type_no, a, b, ord)
		JOIN {object_key} a ON a.type_no = u.type_no AND a.ctx_no = 0 AND a.sig_hash = decode(u.a, 'hex')
		JOIN {object_key} b ON b.type_no = u.type_no AND b.ctx_no = 0 AND b.sig_hash = decode(u.b, 'hex') AND b.obj_no = a.obj_no
		JOIN {object} o ON o.obj_no = a.obj_no
		WHERE a.bound_seq = $4 OR b.bound_seq = $4 ORDER BY u.ord`), pq.Array(types), pq.Array(as), pq.Array(bs), c.seq)
	if err != nil {
		c.fail(dbErr(err, "find the keys a decision of same brought together"))
		return
	}
	defer func() { _ = rows.Close() }()
	found := map[int]string{}
	var order []int
	for rows.Next() {
		var ord int
		var ref string
		if err := rows.Scan(&ord, &ref); err != nil {
			c.fail(dbErr(err, "read the keys a decision of same brought together"))
			return
		}
		found[ord-1], order = ref, append(order, ord-1)
	}
	if err := rows.Err(); err != nil {
		c.fail(dbErr(err, "read the keys a decision of same brought together"))
		return
	}
	for _, i := range order {
		c.join(i, found[i])
	}
}

// join records that the other object of the decision is one with the object ref that holds both keys: the one that goes is the second of the pair, or the first when the second
// is the object that holds them (the ids of a KG made again may be neither, and then the first that has no record).
func (c *stagedChunk) join(i int, ref string) {
	j := c.ap.Joins[i]
	for _, gone := range []string{j.Pair[1], j.Pair[0]} {
		if gone == ref {
			continue
		}
		n := c.exec("record the merge of a decision of same", pgschema.BornMergeSQL(c.a.rec.Schema()), ref, gone, c.ap.KG.String(), c.seq, j.TypeID)
		if n > 0 || ref == j.Pair[0] || ref == j.Pair[1] {
			return
		}
	}
}
