package pgduplicates

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The records that stand under links (ADR-0255 decision 3). A record keeps the number of the link its From end makes, and the checks of an ingest run look at it to tell the links
// a record made (which the run makes again or takes out) from the links no ingestion made (which stay as they are). A merge and a split give links new numbers: the link a merge puts
// at the survivor in the place of one of the absorbed object is a new link, and so is a link a split gives back. The records are moved to the new links with them, or the run that
// reads a record again while the objects are merged takes the link at the survivor for one no ingestion made, keeps it, and does not make the link the record makes now.

// linkNosSQL are the numbers a link has had: it has more than one when it was closed and made again.
const linkNosSQL = `SELECT link_no FROM {link} WHERE ref = $1 UNION SELECT link_no FROM {hist} WHERE ref = $1`

// moveRefsSQL makes the references of the From ends that stand under a link of the numbers $1 stand under the link of the number $2. $3 are the records (the references the
// links name them by, source/dataset/key) it is for, or none for all of them.
const moveRefsSQL = `UPDATE {rref} r SET target_no = $2 WHERE r.role = {FROM} AND r.target_no = ANY($1::bigint[]) AND r.target_no <> $2 AND (cardinality($3::text[]) = 0 OR EXISTS (
	SELECT 1 FROM ` + pgschema.TableSourceState + ` s JOIN ` + pgschema.TableSourceDataset + ` d ON d.dataset_no = r.dataset_no
	WHERE s.src_no = r.src_no AND (s.source_id || '/' || d.dataset_id || '/' || replace(r.key, chr(31), '|')) = ANY($3::text[])))`

// MoveLinkRefs implements duplicates.Ledger.
func (s *Store) MoveLinkRefs(ctx context.Context, kg graph.KGID, moves []duplicates.LinkMove) error {
	if len(moves) == 0 {
		return nil
	}
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		schema, e := schemaOf(ctx, tx, kg)
		if e != nil {
			return e
		}
		for _, m := range moves {
			if e := moveRefs(ctx, tx, schema, m.Old.String(), m.New.String(), m.Refs); e != nil {
				return e
			}
		}
		return nil
	})
	return pgconn.DBErr(err, "move the records to the links that took their place")
}

// moveRefs moves the references of the records (all of them when refs is empty) from the link old to the link new, by their references. A link that is not there, or that has not
// been there, has no number and nothing moves.
func moveRefs(ctx context.Context, tx *sql.Tx, schema, old, now string, refs []string) error {
	var no int64
	if e := tx.QueryRowContext(ctx, linkQuery(schema, `SELECT link_no FROM {link} WHERE ref = $1`), now).Scan(&no); e == sql.ErrNoRows {
		return nil
	} else if e != nil {
		return e
	}
	rows, e := tx.QueryContext(ctx, linkQuery(schema, linkNosSQL), old)
	if e != nil {
		return e
	}
	var nos []int64
	for rows.Next() {
		var n int64
		if e := rows.Scan(&n); e != nil {
			_ = rows.Close()
			return e
		}
		nos = append(nos, n)
	}
	if e := rows.Close(); e != nil {
		return e
	}
	if e := rows.Err(); e != nil || len(nos) == 0 {
		return e
	}
	_, e = tx.ExecContext(ctx, linkQuery(schema, moveRefsSQL), textArray(nosText(nos)), no, textArray(refs))
	return e
}

// moveMergedRefs moves the records of the links a merge moved (the pairs the identity event of the merge keeps) to the links they were moved to.
func moveMergedRefs(ctx context.Context, tx *sql.Tx, schema string, mergeSeq int64, absorbed int64) error {
	var raw []byte
	e := tx.QueryRowContext(ctx, `SELECT link_ref_map FROM `+pgschema.Qualified(schema, pgschema.TableIdentityEvent)+` WHERE change_seq = $1 AND event_kind = 'merge' AND retired_obj_no = $2`, mergeSeq, absorbed).Scan(&raw)
	if e == sql.ErrNoRows {
		return nil
	}
	if e != nil {
		return e
	}
	var pairs [][2]string
	if e := json.Unmarshal(raw, &pairs); e != nil {
		return e
	}
	for _, p := range pairs {
		if e := moveRefs(ctx, tx, schema, p[0], p[1], nil); e != nil {
			return e
		}
	}
	return nil
}

// linkQuery writes the names of the tables of the KG and the codes into a statement.
func linkQuery(schema, q string) string {
	return strings.NewReplacer("{link}", pgschema.Qualified(schema, pgschema.TableLink), "{hist}", pgschema.Qualified(schema, pgschema.TableLinkHist),
		"{rref}", pgschema.Qualified(schema, pgschema.TableRecordRef), "{FROM}", strconv.Itoa(int(pgschema.RefRoleLinkFrom))).Replace(q)
}

// nosText are numbers as text.
func nosText(nos []int64) []string {
	out := make([]string, len(nos))
	for i, n := range nos {
		out[i] = strconv.FormatInt(n, 10)
	}
	return out
}
