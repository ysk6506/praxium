package pgingest

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// dump is everything the comparison made, without the numbers the database gives to the rows, as sorted lines of text.
func (s *rdfSetup) rdfDump(t *testing.T) string {
	t.Helper()
	var lines []string
	for _, r := range s.rdfRecords(t) {
		lines = append(lines, fmt.Sprintf("record %s/%s why=%d fields=%s fate=%d opened=%d at=%s:%s", r.Dataset, r.Key, r.Why, r.Fields, r.Fate, r.Opened, r.Page, r.Row))
	}
	for _, w := range s.rdfCalcWaits(t) {
		lines = append(lines, fmt.Sprintf("wait %s/%s kind=%d runs=%d first=%s expired=%t", w.Dataset, w.Key, w.Kind, w.Runs, w.First.Format(time.RFC3339), w.Expired))
	}
	rows, err := s.e.admin.QueryContext(s.e.ctx, fmt.Sprintf(`SELECT r.key, p.kind, p.reason, p.def_no IS NULL FROM "s_%d".calc_problem p JOIN "s_%d".calc_record r ON r.rid = p.rid`, s.ref.KGNo, s.ref.KGNo))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key, kind, reason string
		var noDef bool
		if err := rows.Scan(&key, &kind, &reason, &noDef); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, fmt.Sprintf("problem %s %s %q nodef=%t", key, kind, reason, noDef))
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}
