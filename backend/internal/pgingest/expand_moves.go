package pgingest

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The records that a run moves from one object to another (ADR-0266): the identification binds a record of a feed that makes objects to another object than its
// reference says. calc_move has a row for each such pair of objects, and the rest of the run reads it: the expansion closes an object whose records and keys went
// into another (expRetirable), the computation of the objects leaves only the name of one that was split and lost all of its lines, the difference writes the
// identity events, and the cleaning puts the keys of the records under the parents the run moved.

// movePairsSQL adds the pairs of the records of the range: the object the reference of a feed said and the one the run binds the record to by the same feed. A feed
// that only adds values does not move an object, it goes where its key is. native is true when the object was the record's own, not one a merge had brought it to
// (the copy of its keys keeps the object it was under before).
var movePairsSQL = "WITH {feeds}, " + expRange + " INSERT INTO {move} AS mv (obj_no, to_no, native) SELECT x.target_no, b.target_no, bool_or((SELECT true FROM {rkey} k " +
	"WHERE k.src_no = r.src_no AND k.dataset_no = r.dataset_no AND k.key = r.key AND k.feed_no = b.def_no AND k.before_no IS NOT NULL LIMIT 1) IS NULL) FROM r " +
	"CROSS JOIN LATERAL (SELECT y.def_no, y.target_no FROM {cref} y WHERE y.rid = r.rid AND y.role = " + roleIdent + " AND y.state = " + stateFound + " OFFSET 0) b " +
	"CROSS JOIN LATERAL (SELECT z.target_no FROM {rref} z WHERE z.src_no = r.src_no AND z.dataset_no = r.dataset_no AND z.key = r.key AND z.role = " + roleIdent +
	" AND z.def_no = b.def_no AND z.state = " + stateFound + " OFFSET 0) x " +
	"WHERE x.target_no <> b.target_no AND NOT EXISTS (SELECT 1 FROM feeds f WHERE f.src_no = r.src_no AND f.feed_no = b.def_no AND NOT f.creates) " +
	"GROUP BY 1, 2 ON CONFLICT (obj_no, to_no) DO UPDATE SET native = mv.native OR excluded.native"

// moveLinesSQL marks the pairs whose line went along: a line of the index of the first object is one the run gives the second.
const moveLinesSQL = "UPDATE {move} m SET keyed = true, via = 1 WHERE (SELECT true FROM {okey} o JOIN {newkey} n ON n.type_no = o.type_no AND n.ctx_no = o.ctx_no " +
	"AND n.sig_hash = o.sig_hash WHERE o.obj_no = m.obj_no AND n.obj_no = m.to_no LIMIT 1)"

// moveChildrenSQL marks the pairs of two children that are one because their parents are: a line of the first under a parent that went into another object is,
// under that object, the second's. It is done until it marks none, a context at a time.
const moveChildrenSQL = "UPDATE {move} m SET keyed = true, via = 2 WHERE NOT m.keyed AND (SELECT true FROM {okey} o JOIN {move} p ON p.obj_no = o.ctx_no AND p.keyed " +
	"WHERE o.obj_no = m.obj_no AND o.ctx_no > 0 AND ((SELECT true FROM {newkey} n WHERE n.type_no = o.type_no AND n.ctx_no = p.to_no AND n.sig_hash = o.sig_hash " +
	"AND n.obj_no = m.to_no LIMIT 1) OR (SELECT true FROM {okey} y WHERE y.type_no = o.type_no AND y.ctx_no = p.to_no AND y.sig_hash = o.sig_hash " +
	"AND y.obj_no = m.to_no LIMIT 1)) LIMIT 1)"

// movedKeys marks which of the pairs of the run the keys went along with: the whole of calc_move, once, after the records have been read.
func (e *expRun) movedKeys(ctx context.Context, tx *sql.Tx) error {
	if !e.skipped(ruleMovedKeys) {
		if _, err := tx.ExecContext(ctx, "ANALYZE "+e.t(pgschema.TableCalcMove)); err != nil {
			return dbErr(err, "measure the records that move")
		}
		if _, err := e.exec(ctx, tx, "mark the objects whose keys went along", moveLinesSQL); err != nil {
			return err
		}
		for {
			n, err := e.exec(ctx, tx, "mark the children whose parents took their keys along", moveChildrenSQL)
			if err != nil {
				return err
			}
			if n == 0 {
				break
			}
		}
	}
	return e.enter(ctx, tx, ruleMovedKeys)
}
