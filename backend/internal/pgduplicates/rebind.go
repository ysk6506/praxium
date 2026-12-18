package pgduplicates

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The records that stand under a merged object (ADR-0264 decision 9). The lines of an object, when a run makes its values, are the references of the identity of the records that
// stand under it, and the claims of identifiers of those records. A record that a run does not read again keeps the reference it had to the object it was found under, so after a
// merge the records of the absorbed object would be left out of the values of the survivor the first time a run reads only the other source. The merge therefore gives the
// survivor the references: the ones of the identity that name the absorbed object, and the claims of the same records. A split needs no undoing: it marks the references of the
// objects it touches as not solved (markRecords), every run reads those records again, and the index it gave back finds each record's object.

// rebindSQL give the survivor (the number $2) the references of the records that stand under the absorbed object (the number $1). The claims go first, found by the records whose
// identity reference still names the absorbed object, so that the index of the targets of the identity is what finds them.
var rebindSQL = []string{
	`UPDATE {rref} c SET target_no = $2 FROM {rref} i WHERE i.role = {IDENT} AND i.target_no = $1 AND c.role = {CLAIM} AND c.src_no = i.src_no AND c.dataset_no = i.dataset_no AND c.key = i.key AND c.target_no = $1`,
	`UPDATE {rref} SET target_no = $2 WHERE role = {IDENT} AND target_no = $1`,
}

// rebindRecords moves the references and says how many identity references it moved.
func rebindRecords(ctx context.Context, tx *sql.Tx, schema string, from, to int64) (int, error) {
	if from == to {
		return 0, nil
	}
	q := strings.NewReplacer("{rref}", pgschema.Qualified(schema, pgschema.TableRecordRef), "{IDENT}", strconv.Itoa(int(pgschema.RefRoleIdentity)), "{CLAIM}", strconv.Itoa(int(pgschema.RefRoleClaim)))
	var moved int
	for i, stmt := range rebindSQL {
		res, err := tx.ExecContext(ctx, q.Replace(stmt), from, to)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); i == len(rebindSQL)-1 {
			moved = int(n)
		}
	}
	return moved, nil
}

// Rebind implements duplicates.Ledger: the references of the records of the absorbed object go to the object that holds what was merged (the end of the chain of merges), and
// the record of the merge says so. A record of a merge that has had the work, or that was split, is left as it is.
func (s *Store) Rebind(ctx context.Context, kg graph.KGID, rec duplicates.MergeRecord) (int, error) {
	moved := 0
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		schema, e := schemaOf(ctx, tx, kg)
		if e != nil {
			return e
		}
		var state, survivor string
		var done sql.NullBool
		e = tx.QueryRowContext(ctx, `SELECT state, survivor, rebound FROM dup_merge WHERE kg_id = $1 AND absorbed = $2 FOR UPDATE`, kg.String(), rec.Absorbed).Scan(&state, &survivor, &done)
		if e == sql.ErrNoRows || (e == nil && (state != duplicates.MergeMerged || done.Bool)) {
			return nil
		}
		if e != nil {
			return e
		}
		sNo, aNo, e := objectNos(ctx, tx, schema, survivor, rec.Absorbed)
		if e != nil {
			return e
		}
		holders, _, e := holdersOf(ctx, tx, schema, kg, survivor, sNo)
		if e != nil {
			return e
		}
		if moved, e = rebindRecords(ctx, tx, schema, aNo, holders[len(holders)-1]); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `UPDATE dup_merge SET rebound = true WHERE kg_id = $1 AND absorbed = $2`, kg.String(), rec.Absorbed)
		return e
	})
	return moved, pgconn.DBErr(err, "give the survivor of a merge the records of the absorbed object")
}
