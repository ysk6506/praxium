package pgduplicates

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The ledger of the merges (ADR-0242 decision 4, migrations 0033 and 0034): what a merge moved and how far the application of each decision is. A merge moves the lines of the
// identification index of the absorbed object to the survivor, and a split gives them back; the index is a table of the KG, so this is the one place of the unit that writes one.

var _ duplicates.Ledger = (*Store)(nil)

// schemaOf is the storage schema of the KG.
func schemaOf(ctx context.Context, tx *sql.Tx, kg graph.KGID) (string, error) {
	var no int64
	err := tx.QueryRowContext(ctx, `SELECT kg_no FROM kg_catalog WHERE kg_id = $1`, kg.String()).Scan(&no)
	if err == sql.ErrNoRows {
		return "", kernel.Errorf(graph.CodeKGNotFound, "no KG %q", kg)
	}
	if err != nil {
		return "", err
	}
	return pgschema.SchemaName(no), nil
}

// keyLine is a line of the identification index: the key as the table holds it.
type keyLine struct {
	TypeNo  int    `json:"type_no"`
	CtxNo   int64  `json:"ctx_no"`
	SigHash string `json:"sig_hash"`
}

// Records implements duplicates.Ledger.
func (s *Store) Records(ctx context.Context, kg graph.KGID) ([]duplicates.MergeRecord, error) {
	var out []duplicates.MergeRecord
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT type_id, survivor, absorbed, state, merge_seq, COALESCE(split_seq, 0), identifiers, moves IS NOT NULL, COALESCE(recomputed, false), COALESCE(cause, ''), COALESCE(collisions, '[]'), COALESCE(born, false) FROM dup_merge WHERE kg_id = $1 ORDER BY absorbed`, kg.String())
		if e != nil {
			return e
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var rec duplicates.MergeRecord
			var ids, collisions []byte
			if e := rows.Scan(&rec.Type, &rec.Survivor, &rec.Absorbed, &rec.State, &rec.MergeSeq, &rec.SplitSeq, &ids, &rec.Recontexted, &rec.Recomputed, &rec.Cause, &collisions, &rec.Born); e != nil {
				return e
			}
			if e := json.Unmarshal(collisions, &rec.Collisions); e != nil {
				return e
			}
			if e := json.Unmarshal(ids, &rec.Identifiers); e != nil {
				return e
			}
			out = append(out, rec)
		}
		return rows.Err()
	})
	return out, pgconn.DBErr(err, "read the merges of the duplicates")
}

// Merged implements duplicates.Ledger: the lines of the index of the absorbed object go to the survivor and the record is written, in one transaction. A second call finds no
// line to move and keeps the record as it is.
func (s *Store) Merged(ctx context.Context, kg graph.KGID, rec duplicates.MergeRecord) error {
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		schema, e := schemaOf(ctx, tx, kg)
		if e != nil {
			return e
		}
		survivor, absorbed, e := objectNos(ctx, tx, schema, rec.Survivor, rec.Absorbed)
		if e != nil {
			return e
		}
		keys, e := moveKeys(ctx, tx, schema, absorbed, survivor)
		if e != nil {
			return e
		}
		if e := moveMergedRefs(ctx, tx, schema, rec.MergeSeq, absorbed); e != nil {
			return e
		}
		ids := rec.Identifiers
		if ids == nil {
			ids = []graph.IdentifierRecord{}
		}
		// the survivor is a live object, so a merge that says it went into another is over (ADR-0265): two merges the two ways round would be made again by turns
		if _, e := tx.ExecContext(ctx, `UPDATE dup_merge SET state = 'split', split_seq = $3, moves = '[]'::jsonb, collisions = NULL, recomputed = true WHERE kg_id = $1 AND absorbed = $2 AND state = 'merged'`,
			kg.String(), rec.Survivor, rec.MergeSeq); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO dup_merge (kg_id, type_id, survivor, absorbed, state, merge_seq, keys, identifiers, cause, applied_at)
			VALUES ($1, $2, $3, $4, 'merged', $5, $6::jsonb, $7::jsonb, NULLIF($8, ''), now())
			ON CONFLICT (kg_id, absorbed) DO UPDATE SET survivor = EXCLUDED.survivor, state = 'merged', split_seq = NULL,
				merge_seq = CASE WHEN dup_merge.state = 'merged' THEN dup_merge.merge_seq ELSE EXCLUDED.merge_seq END,
				keys = CASE WHEN jsonb_array_length(EXCLUDED.keys) = 0 AND dup_merge.state = 'merged' THEN dup_merge.keys ELSE EXCLUDED.keys END,
				identifiers = CASE WHEN jsonb_array_length(EXCLUDED.identifiers) = 0 AND dup_merge.state = 'merged' THEN dup_merge.identifiers ELSE EXCLUDED.identifiers END,
				moves = CASE WHEN dup_merge.state = 'merged' THEN dup_merge.moves ELSE NULL END,
				collisions = CASE WHEN dup_merge.state = 'merged' THEN dup_merge.collisions ELSE NULL END, cause = EXCLUDED.cause, recomputed = NULL, born = NULL,
				applied_at = now()`,
			kg.String(), rec.Type, rec.Survivor, rec.Absorbed, rec.MergeSeq, jsonText(keys), jsonText(ids), rec.Cause)
		return e
	})
	return pgconn.DBErr(err, "write the record of a merge")
}

// objectNos are the numbers of the registry of two objects by their ids.
func objectNos(ctx context.Context, tx *sql.Tx, schema, survivor, absorbed string) (int64, int64, error) {
	var s, a int64
	q := `SELECT obj_no FROM ` + pgschema.Qualified(schema, pgschema.TableObject) + ` WHERE ref = $1`
	if e := tx.QueryRowContext(ctx, q, survivor).Scan(&s); e != nil {
		return 0, 0, kernel.Errorf(graph.CodeBatchInvalid, "the survivor %s is not in the registry of the KG", survivor)
	}
	if e := tx.QueryRowContext(ctx, q, absorbed).Scan(&a); e != nil {
		return 0, 0, kernel.Errorf(graph.CodeBatchInvalid, "the absorbed object %s is not in the registry of the KG", absorbed)
	}
	return s, a, nil
}

// moveKeys moves the lines of the index of one object to another and says which lines moved.
func moveKeys(ctx context.Context, tx *sql.Tx, schema string, from, to int64) ([]keyLine, error) {
	rows, err := tx.QueryContext(ctx, `UPDATE `+pgschema.Qualified(schema, pgschema.TableObjectKey)+` SET obj_no = $2 WHERE obj_no = $1 RETURNING type_no, ctx_no, encode(sig_hash, 'hex')`, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []keyLine{}
	for rows.Next() {
		var l keyLine
		if err := rows.Scan(&l.TypeNo, &l.CtxNo, &l.SigHash); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// Split implements duplicates.Ledger: the lines of the index the merge moved go back to the absorbed object, its records become starting records of the next compute (the
// references of the records to it are marked as not solved, which every run reads), and the record is marked as split.
func (s *Store) Split(ctx context.Context, kg graph.KGID, absorbed string, seq int64) error {
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		schema, e := schemaOf(ctx, tx, kg)
		if e != nil {
			return e
		}
		var survivor string
		var raw, moves []byte
		var born bool
		e = tx.QueryRowContext(ctx, `SELECT survivor, keys, moves, COALESCE(born, false) FROM dup_merge WHERE kg_id = $1 AND absorbed = $2`, kg.String(), absorbed).Scan(&survivor, &raw, &moves, &born)
		if e == sql.ErrNoRows {
			return kernel.Errorf(graph.CodeBatchInvalid, "no merge of %s is recorded", absorbed)
		}
		if e != nil {
			return e
		}
		var keys []keyLine
		if e := json.Unmarshal(raw, &keys); e != nil {
			return e
		}
		sNo, aNo, e := objectNos(ctx, tx, schema, survivor, absorbed)
		if e != nil {
			return e
		}
		holders, top, e := holdersOf(ctx, tx, schema, kg, survivor, sNo)
		if e != nil {
			return e
		}
		for _, h := range holders {
			if e := returnKeys(ctx, tx, schema, keys, h, aNo); e != nil {
				return e
			}
		}
		if e := dropBornKeys(ctx, tx, schema, kg, survivor, bornHolders(born, holders)); e != nil {
			return e
		}
		if e := markRecords(ctx, tx, schema, kg, top); e != nil {
			return e
		}
		if e := dropMoves(ctx, tx, schema, moves); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `UPDATE dup_merge SET state = 'split', split_seq = $3, moves = '[]'::jsonb, collisions = NULL, recomputed = NULL, applied_at = now() WHERE kg_id = $1 AND absorbed = $2`, kg.String(), absorbed, seq)
		return e
	})
	return pgconn.DBErr(err, "write the record of a split")
}

// holdersOf are the numbers of the objects that may hold what was merged into the survivor: the survivor and, when it was merged into another object after that, the one it
// went into (and so on). The lines of the index of an absorbed object are with the last of them (ADR-0255 decision 4).
func holdersOf(ctx context.Context, tx *sql.Tx, schema string, kg graph.KGID, survivor string, sNo int64) ([]int64, string, error) {
	holders := []int64{sNo}
	top := survivor
	for cur, hops := survivor, 0; hops < maxChain; hops++ {
		var next string
		e := tx.QueryRowContext(ctx, `SELECT survivor FROM dup_merge WHERE kg_id = $1 AND absorbed = $2 AND state = 'merged'`, kg.String(), cur).Scan(&next)
		if e == sql.ErrNoRows {
			break
		}
		if e != nil {
			return nil, "", e
		}
		var no int64
		if e := tx.QueryRowContext(ctx, `SELECT obj_no FROM `+pgschema.Qualified(schema, pgschema.TableObject)+` WHERE ref = $1`, next).Scan(&no); e != nil {
			break
		}
		holders = append(holders, no)
		cur, top = next, next
	}
	return holders, top, nil
}

// markRecords makes the records of the objects the split touches starting records of the next compute (ADR-0255 decision 3): the references of the records to the object that
// holds what was merged (the last of the chain) and to every object merged into it, directly or through others, are marked as not solved, which every run reads. So are the
// records that make a link to one of those objects, from either side: a record whose link end looks for a key that a record of those objects gives (the To side). The key finds
// another object after the split than it did while they were merged, and a record is only read again when one of its references is not solved or its row changes. The
// reference the record keeps of its link is left as it is: it says which link the record stands under, and the run that reads the record makes its link again and closes the old
// one. The absorbed object takes its values from its records again, and the survivor takes the ones it lost with them.
func markRecords(ctx context.Context, tx *sql.Tx, schema string, kg graph.KGID, top string) error {
	held := `SELECT o.obj_no FROM ` + pgschema.Qualified(schema, pgschema.TableObject) + ` o WHERE o.ref IN (
			WITH RECURSIVE held(ref) AS (SELECT $2::text COLLATE "C" UNION SELECT m.absorbed FROM dup_merge m JOIN held h ON m.survivor = h.ref WHERE m.kg_id = $1 AND m.state = 'merged')
			SELECT ref FROM held)`
	ref := pgschema.Qualified(schema, pgschema.TableRecordRef)
	if _, err := tx.ExecContext(ctx, `UPDATE `+ref+` SET state = $4 WHERE role = $5 AND state = $3 AND target_no IN (`+held+`)`,
		kg.String(), top, pgschema.RefResolved, pgschema.RefUnresolved, pgschema.RefRoleIdentity); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE `+ref+` i SET state = $4 WHERE i.role = $5 AND i.state = $3 AND EXISTS (
		SELECT 1 FROM `+ref+` x JOIN `+ref+` y ON y.role = $7 AND y.src_no = x.src_no AND y.def_no = x.def_no AND y.lookup_hash = x.lookup_hash
		WHERE x.role = $6 AND x.src_no = i.src_no AND x.dataset_no = i.dataset_no AND x.key = i.key AND x.lookup_hash IS NOT NULL AND y.target_no IN (`+held+`))`,
		kg.String(), top, pgschema.RefResolved, pgschema.RefUnresolved, pgschema.RefRoleIdentity, pgschema.RefRoleLinkFrom, pgschema.RefRoleLinkTo)
	return err
}

// maxChain is how many merges one follows from an object to the one that holds what was merged into it.
const maxChain = 64

// returnKeys gives the lines a merge moved back to the absorbed object; a line another object holds now is left where it is.
func returnKeys(ctx context.Context, tx *sql.Tx, schema string, keys []keyLine, from, to int64) error {
	for _, k := range keys {
		if _, err := tx.ExecContext(ctx, `UPDATE `+pgschema.Qualified(schema, pgschema.TableObjectKey)+` SET obj_no = $1 WHERE obj_no = $2 AND type_no = $3 AND ctx_no = $4 AND sig_hash = decode($5, 'hex')`,
			to, from, k.TypeNo, k.CtxNo, k.SigHash); err != nil {
			return err
		}
	}
	return nil
}

// SetApply implements duplicates.Ledger.
func (s *Store) SetApply(ctx context.Context, kg graph.KGID, k duplicates.ApplyKey, state string, problems []duplicates.ApplyProblem) error {
	typeID := k.TypeID
	a, b := duplicates.Pair(k.A, k.B)
	if problems == nil {
		problems = []duplicates.ApplyProblem{}
	}
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		if state == "" {
			_, e := tx.ExecContext(ctx, `DELETE FROM dup_apply WHERE kg_id = $1 AND obj_a = $2 AND obj_b = $3`, kg.String(), a.String(), b.String())
			return e
		}
		_, e := tx.ExecContext(ctx, `INSERT INTO dup_apply (kg_id, type_id, obj_a, obj_b, state, problems, updated_at) VALUES ($1, $2, $3, $4, $5, $6::jsonb, now())
			ON CONFLICT (kg_id, obj_a, obj_b) DO UPDATE SET state = EXCLUDED.state, problems = EXCLUDED.problems, updated_at = now()`,
			kg.String(), typeID, a.String(), b.String(), state, jsonText(problems))
		return e
	})
	return pgconn.DBErr(err, "keep how far the application of a decision is")
}

// ApplyOf reads how far the application of the pairs is, by the id of the candidate of each.
func (s *Store) ApplyOf(ctx context.Context, kg graph.KGID, ids ...string) (map[string]duplicates.ApplyView, error) {
	out := map[string]duplicates.ApplyView{}
	if len(ids) == 0 {
		return out, nil
	}
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT c.candidate_id, a.state, a.problems FROM dup_apply a JOIN dup_candidate c ON c.kg_id = a.kg_id AND c.obj_a = a.obj_a AND c.obj_b = a.obj_b
			WHERE a.kg_id = $1 AND c.candidate_id = ANY($2::text[])`, kg.String(), textArray(ids))
		if e != nil {
			return e
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			var v duplicates.ApplyView
			var raw []byte
			if e := rows.Scan(&id, &v.State, &raw); e != nil {
				return e
			}
			if e := json.Unmarshal(raw, &v.Problems); e != nil {
				return e
			}
			out[id] = v
		}
		return rows.Err()
	})
	return out, pgconn.DBErr(err, "read how far the application of the decisions is")
}

// MarkMergedWithoutDecision implements duplicates.Ledger.
func (s *Store) MarkMergedWithoutDecision(ctx context.Context, kg graph.KGID, typeID string, a, b graph.ObjectID, on bool) error {
	a, b = duplicates.Pair(a, b)
	id := duplicates.CandidateID(typeID, a, b)
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		if on {
			_, e := tx.ExecContext(ctx, `INSERT INTO dup_candidate (kg_id, `+candidateColumns+`) VALUES ($1, $2, $3, $4, $5, 'none', 0, '[]', '[]', 0, 0, 'merged_without_decision', '', NULL)
				ON CONFLICT (kg_id, candidate_id) DO UPDATE SET state = 'merged_without_decision', decision = '', stale_at = NULL`, kg.String(), id, typeID, a.String(), b.String())
			return e
		}
		if _, e := tx.ExecContext(ctx, `DELETE FROM dup_candidate WHERE kg_id = $1 AND candidate_id = $2 AND verdict = 'none' AND state = 'merged_without_decision'`, kg.String(), id); e != nil {
			return e
		}
		_, e := tx.ExecContext(ctx, `UPDATE dup_candidate SET state = 'open' WHERE kg_id = $1 AND candidate_id = $2 AND state = 'merged_without_decision'`, kg.String(), id)
		return e
	})
	return pgconn.DBErr(err, "mark a merge no decision asks for")
}

// textArray is the text of an array of strings as a statement takes it with a cast (::text[]), each element quoted.
func textArray(ids []string) string {
	q := make([]string, len(ids))
	for i, id := range ids {
		q[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(id) + `"`
	}
	return "{" + strings.Join(q, ",") + "}"
}

// SurvivorHopSQL is the point lookup that says, for old ids, the object each was merged into by one merge, as the KG was at a change number: a merge counts from the change number it was
// applied at and stops counting at the change number of its split. It reads the ledger of the merges by its key (the KG and the id of the absorbed object), never the identity history.
// It is exported so that the test of its plan asks the database about the same text.
const SurvivorHopSQL = `SELECT absorbed, survivor FROM dup_merge WHERE kg_id = $1 AND absorbed = ANY($2::text[]) AND merge_seq <= $3 AND (state = 'merged' OR split_seq > $3)`

// KeyHolders implements duplicates.Ledger.
func (s *Store) KeyHolders(ctx context.Context, kg graph.KGID, typeNo int, sigs []string) ([]string, error) {
	var out []string
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		schema, e := schemaOf(ctx, tx, kg)
		if e != nil {
			return e
		}
		rows, e := tx.QueryContext(ctx, `SELECT DISTINCT o.ref FROM `+pgschema.Qualified(schema, pgschema.TableObjectKey)+` k JOIN `+pgschema.Qualified(schema, pgschema.TableObject)+` o ON o.obj_no = k.obj_no
			WHERE k.type_no = $1 AND k.ctx_no = 0 AND k.sig_hash IN (SELECT decode(x, 'hex') FROM unnest($2::text[]) x) ORDER BY 1`, typeNo, textArray(sigs))
		if e != nil {
			return e
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var ref string
			if e := rows.Scan(&ref); e != nil {
				return e
			}
			out = append(out, ref)
		}
		return rows.Err()
	})
	return out, pgconn.DBErr(err, "find the objects that hold a key")
}

// SurvivorsOf implements kgread.SurvivorBook: the object each old id stands for by the merges of the ledger, followed through the chain of merges (duplicates.FollowMerges), for the ids that
// were merged. at is the change number of the read, or 0 for the head. A merge that was split is not followed.
func (s *Store) SurvivorsOf(ctx context.Context, kg graph.KGID, ids []string, at int64) (map[string]string, error) {
	if at <= 0 {
		at = math.MaxInt64
	}
	step := func(ctx context.Context, heads []string) (map[string]string, error) {
		out := map[string]string{}
		err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
			rows, e := tx.QueryContext(ctx, SurvivorHopSQL, kg.String(), textArray(heads), at)
			if e != nil {
				return e
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var from, to string
				if e := rows.Scan(&from, &to); e != nil {
					return e
				}
				out[from] = to
			}
			return rows.Err()
		})
		return out, pgconn.DBErr(err, "look up the survivors of old ids")
	}
	return duplicates.FollowMerges(ctx, ids, step)
}
