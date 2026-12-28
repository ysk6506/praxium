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

// The range a merge or a split touches is computed again from the records (ADR-0265): the ledger marks the records of the range as not solved, which every run reads, and keeps
// that the computing is still to do until the run that did it was applied.

// scopeSQL are the numbers of the objects of the range: the objects of the pairs ($2) and every object merged into one of them, directly or through others, and the objects a
// link joins to one of those, among which are the ones whose key has it for a context, in whatever place.
const scopeSQL = `WITH RECURSIVE held(ref) AS (SELECT u.ref COLLATE "C" FROM unnest($2::text[]) AS u(ref)
		UNION SELECT m.absorbed FROM dup_merge m JOIN held h ON m.survivor = h.ref WHERE m.kg_id = $1 AND m.state = 'merged'),
	mine AS (SELECT o.obj_no FROM {object} o WHERE o.ref IN (SELECT ref FROM held))
	SELECT obj_no FROM mine
	UNION SELECT l.src FROM {link} l WHERE l.dst IN (SELECT obj_no FROM mine)
	UNION SELECT l.dst FROM {link} l WHERE l.src IN (SELECT obj_no FROM mine)`

// markScopeSQL mark the records of the range ({scope}) as not solved: their own identity, and the identity of the records that make a link whose end looks for a key that a record
// of the range gives (the To side). A record whose row is not kept under the declaration its dataset has now cannot be read, so it is left as it is.
var markScopeSQL = []string{
	`UPDATE {rref} x SET state = {UNRESOLVED} WHERE x.role = {IDENT} AND x.state = {RESOLVED} AND x.target_no IN ({scope}) AND {readable}`,
	`UPDATE {rref} x SET state = {UNRESOLVED} WHERE x.role = {IDENT} AND x.state = {RESOLVED} AND EXISTS (
		SELECT 1 FROM {rref} f JOIN {rref} t ON t.role = {TO} AND t.src_no = f.src_no AND t.def_no = f.def_no AND t.lookup_hash = f.lookup_hash
		WHERE f.role = {FROM} AND f.src_no = x.src_no AND f.dataset_no = x.dataset_no AND f.key = x.key AND f.lookup_hash IS NOT NULL AND t.target_no IN ({scope})) AND {readable}`,
}

// Computing implements duplicates.Ledger. A run whose lease ran out has no worker: it is not waited for.
func (s *Store) Computing(ctx context.Context, kg graph.KGID) (bool, error) {
	var busy bool
	err := s.pool.Tx(ctx, pgconn.RoleApplier, true, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_run WHERE kg_id = $1 AND stage = 'computing' AND lease_until > now())`, kg.String()).Scan(&busy)
	})
	return busy, pgconn.DBErr(err, "look for a run that is computing")
}

// MarkScope implements duplicates.Ledger.
func (s *Store) MarkScope(ctx context.Context, kg graph.KGID, recs []duplicates.MergeRecord) error {
	ids := make([]string, 0, 2*len(recs))
	for _, r := range recs {
		ids = append(ids, r.Survivor, r.Absorbed)
	}
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		schema, e := schemaOf(ctx, tx, kg)
		if e != nil {
			return e
		}
		scope := scopeText(schema)
		for _, stmt := range markScopeSQL {
			if _, e := tx.ExecContext(ctx, markText(stmt, schema, scope), kg.String(), textArray(ids)); e != nil {
				return e
			}
		}
		return nil
	})
	return pgconn.DBErr(err, "mark the records of the range that is computed again")
}

// Recomputed implements duplicates.Ledger.
func (s *Store) Recomputed(ctx context.Context, kg graph.KGID, recs []duplicates.MergeRecord) error {
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		for _, r := range recs {
			// a record that another pass merged or split since it was read is still to do
			if _, e := tx.ExecContext(ctx, `UPDATE dup_merge SET recomputed = true WHERE kg_id = $1 AND absorbed = $2 AND state = $3 AND merge_seq = $4`,
				kg.String(), r.Absorbed, r.State, r.MergeSeq); e != nil {
				return e
			}
		}
		_, e := tx.ExecContext(ctx, `UPDATE dup_apply SET state = $3, updated_at = now() WHERE kg_id = $1 AND state = $2`, kg.String(), duplicates.ApplyRunning, duplicates.ApplyApplied)
		return e
	})
	return pgconn.DBErr(err, "write that the range was computed again")
}

func scopeText(schema string) string {
	return strings.NewReplacer("{object}", pgschema.Qualified(schema, pgschema.TableObject), "{link}", pgschema.Qualified(schema, pgschema.TableLink)).Replace(scopeSQL)
}

func markText(stmt, schema, scope string) string {
	raw := pgschema.Qualified(schema, pgschema.TableRawRecord)
	readable := "EXISTS (SELECT 1 FROM " + raw + " w JOIN " + pgschema.TableSourceDataset + " d ON d.dataset_no = w.dataset_no AND d.decl_rev = w.decl_rev " +
		"WHERE w.src_no = x.src_no AND w.dataset_no = x.dataset_no AND w.key = x.key)"
	n := func(v int16) string { return strconv.Itoa(int(v)) }
	return strings.NewReplacer("{scope}", scope, "{readable}", readable, "{rref}", pgschema.Qualified(schema, pgschema.TableRecordRef),
		"{IDENT}", n(pgschema.RefRoleIdentity), "{FROM}", n(pgschema.RefRoleLinkFrom), "{TO}", n(pgschema.RefRoleLinkTo),
		"{RESOLVED}", n(pgschema.RefResolved), "{UNRESOLVED}", n(pgschema.RefUnresolved)).Replace(stmt)
}

// MergeCauses are, of the merges applied at the change numbers given, the ones a merge of parents made: the absorbed parent by the change number.
func (s *Store) MergeCauses(ctx context.Context, kg graph.KGID, seqs []int64) (map[int64]string, error) {
	out := map[int64]string{}
	list := make([]string, len(seqs))
	for i, n := range seqs {
		list[i] = strconv.FormatInt(n, 10)
	}
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT merge_seq, cause FROM dup_merge WHERE kg_id = $1 AND cause IS NOT NULL AND merge_seq = ANY($2::bigint[])`, kg.String(), textArray(list))
		if e != nil {
			return e
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var seq int64
			var cause string
			if e := rows.Scan(&seq, &cause); e != nil {
				return e
			}
			out[seq] = cause
		}
		return rows.Err()
	})
	return out, pgconn.DBErr(err, "read why merges were made")
}
