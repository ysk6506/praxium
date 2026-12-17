package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

var _ ingest.RunWarningKeeper = (*Store)(nil)

// countsWarnings is where the counts of a run keep its warnings (ingest.RunWarning), as a list of objects; the oldest comes first.
const countsWarnings = "outcome_warnings"

// AddRunWarning keeps a warning with a run that is over, in the counts of its record (ADR-0250): see ingest.RunWarningKeeper. It is written in a transaction of its
// own and takes no lease, since the warning is told after the end of the run, and it needs no table of its own. A warning of the same code and dataset that is kept
// already is replaced by this one and goes last. The words of the cause are taken out of the shapes of a secret before they are kept.
func (s *Store) AddRunWarning(ctx context.Context, no int64, w ingest.RunWarning) error {
	if w.Code == "" {
		return kernel.Errorf(kernel.CodeInvalidValue, "a warning of a run has a code")
	}
	w.Cause = ingest.CleanCause(w.Cause)
	text, err := json.Marshal(w)
	if err != nil {
		return kernel.Wrap(kernel.CodeInternal, err, "write a warning of the run")
	}
	c := pgschema.ColCounts
	kept := "COALESCE(" + c + " -> '" + countsWarnings + "', '[]'::jsonb)"
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE "+pgschema.TableSyncRun+" SET "+c+" = "+c+" || jsonb_build_object('"+countsWarnings+"', COALESCE((SELECT jsonb_agg(e ORDER BY n) "+
			"FROM jsonb_array_elements("+kept+") WITH ORDINALITY AS t(e, n) WHERE NOT (e ->> 'code' = $2::text AND COALESCE(e ->> 'dataset', '') = $3::text)), '[]'::jsonb) || jsonb_build_array($4::jsonb)) "+
			"WHERE "+pgschema.ColRunNo+" = $1", no, w.Code, w.Dataset, string(text))
		if err != nil {
			return dbErr(err, "write a warning of the run")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
		}
		return nil
	})
}
