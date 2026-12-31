package pgstore

import "github.com/ysk6506/praxium/backend/internal/pgschema"

// A decision of same stands for a merge, so that a decision of different can take it back (ADR-0265). The run that computed the objects noted those of the decisions
// that are one with another and never were (calc_born, ADR-0266 decision 10); the last chunk of its apply records each, after the objects it is one with are there.

// joins records the merges of the objects the run noted.
func (c *stagedChunk) joins() {
	if c.err != nil || len(c.ap.Joins) == 0 || !c.from.Last() {
		return
	}
	types := map[int]string{}
	for _, j := range c.ap.Joins {
		types[j.TypeNo] = j.TypeID
	}
	rows, err := c.tx.QueryContext(c.ctx, c.q(`SELECT ref, into_ref, type_no FROM {calc_born} ORDER BY ref`))
	if err != nil {
		c.fail(dbErr(err, "find the objects of decisions that never were"))
		return
	}
	defer func() { _ = rows.Close() }()
	var born []bornJoin
	for rows.Next() {
		var j bornJoin
		if err := rows.Scan(&j.gone, &j.into, &j.typeNo); err != nil {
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
		c.exec("record the merge of a decision of same", pgschema.BornMergeSQL(c.a.rec.Schema()), j.into, j.gone, c.ap.KG.String(), c.seq, types[j.typeNo])
	}
}

// bornJoin is an object a decision of same made one with another without its ever having been.
type bornJoin struct {
	into, gone string
	typeNo     int
}
