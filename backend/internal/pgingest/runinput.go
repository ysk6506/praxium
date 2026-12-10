package pgingest

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The rows of a run that an envelope or a refresh started are kept in the record of runs beside the run (ADR-0212, ADR-0188): the push is
// answered only once they are written, and a server that takes the run over after a restart reads them from here. They are deleted when the
// run is over.

// SaveRunInput keeps the input of a run: its kind ("envelope" or "refresh") and its bytes. A run that has one already has it replaced.
func (s *Store) SaveRunInput(ctx context.Context, no int64, kind string, payload []byte) error {
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO sync_run_input (run_no, kind, payload) VALUES ($1, $2, $3) ON CONFLICT (run_no) DO UPDATE SET kind = $2, payload = $3",
			no, kind, payload)
		if err != nil {
			return dbErr(err, "keep the rows of the run")
		}
		return nil
	})
}

// ReadRunInput gives the input kept for a run; a run that has none is kernel.CodeNotFound.
func (s *Store) ReadRunInput(ctx context.Context, no int64) (kind string, payload []byte, err error) {
	err = s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, "SELECT kind, payload FROM sync_run_input WHERE run_no = $1", no).Scan(&kind, &payload)
		if isNoRows(err) {
			return kernel.Errorf(kernel.CodeNotFound, "the run %d has no rows kept", no)
		}
		return dbErr(err, "read the rows of the run")
	})
	return kind, payload, err
}

// DropRunInput deletes the input kept for a run; a run that has none is not an error.
func (s *Store) DropRunInput(ctx context.Context, no int64) error {
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM sync_run_input WHERE run_no = $1", no); err != nil {
			return dbErr(err, "drop the rows of the run")
		}
		return nil
	})
}
