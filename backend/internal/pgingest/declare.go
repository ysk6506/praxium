package pgingest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The revision of the declaration of a dataset (decl_rev, ADR-0237). A record is kept with the cells of the declared columns and the revision of the
// declaration it was received by; a record under another revision than its dataset has is not read by the declaration of now (the identification
// leaves it out, ADR-0108) and a source that is received whole receives its row again (sink.go). The revision has to move when the declaration does:
// a run that begins to receive compares the fingerprint of the declaration of each dataset of its plan (ingest.Plan.DeclarationHash) with the one the
// dataset kept, and raises the revision when they are not the same. A dataset that kept none (it was received before the fingerprint was kept, or it is
// new) gets one, and its revision is raised only when a record of it has other cells than the columns the plan declares: that is a record of an
// earlier declaration that no run has made again, and the one a run that failed on it was left with. A dataset put to the KG after this version has an
// empty fingerprint from the start (source.go) and no record, so it is not looked at: its records are the ones runs make, by the declaration they have.
//
// A run that is stopped before its apply changes nothing permanent (ADR-0130), so a fingerprint that moves no revision is not written when the
// receiving begins: the run keeps it in its counts (datasetCount.DeclHash) and the cleaning writes it with the cursors (promoteCursors). A revision that
// is raised is written at once, because the rows the run receives and compares are read by it; a run that is stopped after that leaves the revision
// raised, which is right (the declaration did change) and which the next run, whose source is still marked as changed, receives whole again.

// rawShapeSQL finds a record of the dataset whose cells are not as many as the columns the dataset declares: $1 the source, $2 the dataset and $3 the
// number of the columns. It stops at the first one, and reads the records of the dataset once when there is none, for a dataset that kept no fingerprint.
func rawShapeSQL(table string) string {
	return "SELECT EXISTS (SELECT 1 FROM " + table + " WHERE src_no = $1 AND dataset_no = $2 AND cardinality(fields) <> $3)"
}

// declare raises the revision of every dataset of the plan whose declaration is not the one its records were kept by, and notes in the sink the
// fingerprints that are to be kept when the run succeeds. It says whether it raised a revision: the source is received whole then, as for any other change
// of the declaration.
func declare(ctx context.Context, tx *sql.Tx, sink *Sink, plan *ingest.Plan) (bool, error) {
	ids := make([]string, 0, len(sink.datasets))
	for id := range sink.datasets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	raised := false
	for _, id := range ids {
		hash, ok := plan.DeclarationHash(id)
		if !ok {
			continue
		}
		no := sink.datasets[id]
		var kept []byte
		var none bool
		if err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColDeclHash+" IS NULL, COALESCE("+pgschema.ColDeclHash+", ''::bytea) FROM "+pgschema.TableSourceDataset+" WHERE "+
			pgschema.ColDatasetNo+" = $1", no).Scan(&none, &kept); err != nil {
			return false, dbErr(err, "read the declaration of a dataset")
		}
		if len(kept) > 0 && bytes.Equal(kept, hash) {
			continue
		}
		raise := len(kept) > 0
		if none {
			var err error
			if raise, err = rawShapeDiffers(ctx, tx, sink, no, plan, id); err != nil {
				return false, err
			}
		}
		if !raise {
			sink.declHash[id] = hex.EncodeToString(hash)
			continue
		}
		if _, err := tx.ExecContext(ctx, "UPDATE "+pgschema.TableSourceDataset+" SET "+pgschema.ColDeclHash+" = $2, "+pgschema.ColDeclRev+" = "+pgschema.ColDeclRev+" + 1"+
			" WHERE "+pgschema.ColDatasetNo+" = $1", no, hash); err != nil {
			return false, dbErr(err, "keep the declaration of a dataset")
		}
		raised = true
	}
	return raised, nil
}

// rawShapeDiffers says whether a record kept for the dataset has other cells than the columns the plan declares for it.
func rawShapeDiffers(ctx context.Context, tx *sql.Tx, sink *Sink, no int64, plan *ingest.Plan, id string) (bool, error) {
	columns := 0
	for _, d := range plan.Source.Datasets {
		if d.ID == id {
			columns = len(d.Columns)
		}
	}
	table := pgschema.TableRef(sink.kgNo, pgschema.SourcePartition(pgschema.TableRawRecord, sink.srcNo))
	var differs bool
	err := tx.QueryRowContext(ctx, rawShapeSQL(table), sink.srcNo, no, columns).Scan(&differs)
	return differs, dbErr(err, "look for a record of another declaration")
}
