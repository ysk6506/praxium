package pgingestrun

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
)

// prbPut writes a problem of a record of the source of the setup.
func prbPut(s *pgingestrig.RdfSetup, t *testing.T, src int64, dataset, key, field, kind, reason string) {
	t.Helper()
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_problem (src_no, dataset_no, key, def_no, field, kind, reason) VALUES ($1, $2, $3, 0, $4, $5, $6)`, s.Ref.KGNo),
		src, s.RdfNo(dataset), key, field, kind, reason)
}
