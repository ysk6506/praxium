package pgstore

import (
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// A decision of same stands for a merge, so that a decision of different can take it back (ADR-0265). The run that computed the objects noted those of the decisions
// that are one with another and never were, and the old ids that are told as another object (calc_born, ADR-0266 decision 10); the last chunk of its apply records each,
// after the objects they are one with are there.

// joins records the merges of the objects the run noted.
func (c *stagedChunk) joins() {
	if c.err != nil || !c.from.Last() {
		return
	}
	rows, err := c.tx.QueryContext(c.ctx, c.q(`SELECT ref, into_ref, cause, rep_hash, rep_feed, COALESCE(absorbed_keys::text, '') FROM {calc_born} ORDER BY ref`))
	if err != nil {
		c.fail(dbErr(err, "find the objects of decisions that never were"))
		return
	}
	defer func() { _ = rows.Close() }()
	var born []bornJoin
	for rows.Next() {
		var j bornJoin
		if err := rows.Scan(&j.gone, &j.into, &j.cause, &j.repHash, &j.repFeed, &j.keys); err != nil {
			c.fail(dbErr(err, "read the objects of decisions that never were"))
			return
		}
		born = append(born, j)
	}
	if err := rows.Err(); err != nil {
		c.fail(dbErr(err, "read the objects of decisions that never were"))
		return
	}
	for _, j := range born {
		c.exec("record the merge of a decision of same or of an old id", pgschema.BornMergeSQL(c.a.rec.Schema()), j.into, j.gone, c.seq, j.cause, j.repHash, j.repFeed, j.keys)
	}
}

// bornJoin is a merge the apply writes that no difference has a row for: an object a decision of same made one with another without its ever having been, or an old id
// that is told as another object than the merges lead to (cause redirect).
type bornJoin struct {
	into, gone, cause string
	// keys are the keys of the absorbed object as the column holds them, empty when none are known
	keys    string
	repHash []byte
	repFeed sql.NullInt32
}
