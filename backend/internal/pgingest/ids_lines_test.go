package pgingest

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// [REQ-1950] [REQ-1952] [REQ-1956]
// The lines of the objects of a computation (the references of their records, kept and the run's own) are read one reference at a time by
// the number of the record, whatever the statistics of the table of the references say. The table is filled by the run, so the server may
// have seen it empty when it planned, and a plain join of a reference to its record was then read as a merge in the order of the record
// numbers once for each object: the computation of everything after a run of one source that was small took tens of seconds for forty
// thousand objects and grew with the square of them (ADR-0259).
func TestIdsTheLinesOfTheObjectsOfAComputationAreReadByTheNumberOfTheRecordWhateverTheStatisticsOfTheReferencesSay(t *testing.T) {
	const objects = 40_000
	s := rdfNew(t, pgiPlan(t, idsSource, idsMapping))
	idsFill(t, s, objects, true)
	k := s.ref.KGNo
	// the statistics of the references are the ones a small run left: two references with the lowest numbers of records. The run that is
	// computed now fills the table anew, and the server does not see that before the statistics are made again.
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".calc_ref (rid, role, def_no, sub, lookup_hash, target_no, state, retirable) SELECT i, %d, 0, 0, NULL, i, %d, false FROM generate_series(1, 2) i`,
		k, pgschema.RefRoleIdentity, pgschema.RefResolved))
	s.e.exec(t, fmt.Sprintf(`ANALYZE "s_%[1]d".calc_ref, "s_%[1]d".calc_object`, k))
	s.e.exec(t, fmt.Sprintf(`DELETE FROM "s_%d".calc_ref`, k))
	s.e.exec(t, fmt.Sprintf(`UPDATE "s_%d".calc_record SET dataset_no = (SELECT min(dataset_no) FROM source_dataset WHERE src_no = %d)`, k, s.ref.SrcNo))
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".calc_object (obj_no, why) SELECT i, 1 FROM generate_series(1, %d) i`, k, objects))
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".calc_ref (rid, role, def_no, sub, lookup_hash, target_no, state, retirable) SELECT i, %d, 0, 0, NULL, i, %d, false FROM generate_series(1, %d) i`,
		k, pgschema.RefRoleIdentity, pgschema.RefResolved, objects))
	r := &rcpRun{sp: s.e.st.space(k), runNo: 1}
	query := r.q(rcpLinesSQL)

	ctx, cancel := context.WithTimeout(s.e.ctx, 3*time.Minute)
	defer cancel()
	tx, err := s.e.admin.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL statement_timeout = '30s'"); err != nil {
		t.Fatal(err)
	}
	var plan []string
	rows, err := tx.QueryContext(ctx, "EXPLAIN (COSTS OFF) "+query, 0, int64(objects), "{}")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(plan, "\n"); strings.Contains(text, "Merge Join") {
		t.Errorf("the lines of the objects are read by a merge join:\n%s", text)
	}
	began := idnNow.Now()
	lines, err := tx.QueryContext(ctx, query, 0, int64(objects), "{}")
	if err != nil {
		t.Fatalf("the lines of %d objects were not read in 30 seconds: %v", objects, err)
	}
	n := 0
	for lines.Next() {
		n++
	}
	if err := lines.Err(); err != nil {
		t.Fatalf("the lines of %d objects were not read in 30 seconds: %v", objects, err)
	}
	_ = lines.Close()
	t.Logf("the %d lines of %d objects are read in %v", n, objects, idnNow.Now().Sub(began))
	if n != objects {
		t.Errorf("the lines of the objects are %d, not %d", n, objects)
	}
}
