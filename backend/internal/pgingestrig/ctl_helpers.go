package pgingestrig

import (
	"fmt"
)

// ctlProblems is the problems the records of the KG have, as dataset/key/kind, in that order.
func CtlProblems(s *RdfSetup, t TB) string {
	t.Helper()
	return s.E.Text(t, fmt.Sprintf(`SELECT COALESCE(string_agg(d.dataset_id || '/' || p.key || '/' || p.kind, ' ' ORDER BY d.dataset_id, p.key COLLATE "C", p.kind), '')
		FROM "s_%d".record_problem p JOIN source_dataset d ON d.dataset_no = p.dataset_no`, s.Ref.KGNo))
}
