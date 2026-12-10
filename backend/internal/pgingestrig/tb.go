package pgingestrig

import "github.com/ysk6506/praxium/backend/internal/pgconn"

// TB is the part of *testing.T that the helpers use; a test passes its *testing.T.
type TB interface {
	pgconn.TB
	pgconn.ParallelTB
	Fatal(args ...any)
	Error(args ...any)
	Errorf(format string, args ...any)
	Log(args ...any)
}
