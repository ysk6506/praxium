package pgconn

import (
	"context"
	"database/sql"
)

// EventLogState is the key the ids of the events of the server are made with and the number of this start of the server, kept in the database so
// that a restart does not make every id given before unreadable as the id of another log (ADR-0212). The first call keeps fresh as the key; every
// call counts one start, and gives the number. The events themselves are in the memory of the server and a restart loses them: an id of an earlier
// start is told apart from one that was never given by this number.
func (p *Pool) EventLogState(ctx context.Context, fresh []byte) (key []byte, epoch int64, err error) {
	err = p.Tx(ctx, RoleApplier, false, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO event_log_state (only_row, id_key, epoch) VALUES (1, $1, 0) ON CONFLICT (only_row) DO NOTHING`, fresh); err != nil {
			return DBErr(err, "keep the key of the ids of events")
		}
		err := tx.QueryRowContext(ctx, `UPDATE event_log_state SET epoch = epoch + 1 WHERE only_row = 1 RETURNING id_key, epoch`).Scan(&key, &epoch)
		return DBErr(err, "count the start of the server")
	})
	return key, epoch, err
}
