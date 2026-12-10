package pgstorerig

import (
	"context"
	"database/sql"
	"time"
)

// qscClock is the clock of the database server (clock_timestamp advances inside a transaction), so a test measures a time without
// reading the clock of the process.
func QscClock(t TB, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}) time.Time {
	t.Helper()
	var now time.Time
	if err := q.QueryRowContext(context.Background(), `SELECT clock_timestamp()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	return now
}
