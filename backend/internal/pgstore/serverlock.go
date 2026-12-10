package pgstore

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// TakeServerLock takes the lock that lets one server at a time run on the database (ADR-0212): see pgconn.Pool.TakeServerLock. The lock is
// held on a connection of its own, one more than the pools of the store, until Release.
func (s *Store) TakeServerLock(ctx context.Context, opts pgconn.ServerLockOptions) (*pgconn.ServerLock, error) {
	return s.rt.all()[0].pool.TakeServerLock(ctx, opts)
}

// EventLogState gives the key the ids of the events of the server are made with and the number of this start of it, kept in the database across
// restarts (ADR-0212): see pgconn.Pool.EventLogState.
func (s *Store) EventLogState(ctx context.Context, fresh []byte) ([]byte, int64, error) {
	return s.rt.all()[0].pool.EventLogState(ctx, fresh)
}
