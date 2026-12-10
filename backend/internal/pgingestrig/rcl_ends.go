package pgingestrig

import (
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// rclTakeOver lets the lease of the run run out and has another server take the run over.
func RclTakeOver(s *RdfSetup, t TB, l ingest.RunLease, owner string) ingest.RunLease {
	t.Helper()
	s.E.Expire(t, l.No)
	next, err := s.E.St.AcquireRun(s.E.Ctx, l.No, owner, l.Term)
	if err != nil {
		t.Fatal(err)
	}
	return next
}
