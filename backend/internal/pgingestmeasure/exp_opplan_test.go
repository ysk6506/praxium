package pgingestmeasure

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"testing"
)

const expOpShared = 200

const expOpUnrelated = 30_000

// expOpReadsInto adds up, for each statement of the expansion (by what it says it does), the rows it read in every unit, in the plan the
// server chooses. The statement is run in a savepoint that is rolled back, and then runs for good.
func expOpReadsInto(total map[string]float64) func(tx *sql.Tx, what, query string, args []any) {
	return func(tx *sql.Tx, what, query string, args []any) {
		if _, err := tx.Exec("SAVEPOINT exp_op_plan"); err != nil {
			panic(err)
		}
		defer func() {
			if _, err := tx.Exec("ROLLBACK TO SAVEPOINT exp_op_plan"); err != nil {
				panic(err)
			}
		}()
		var doc []byte
		if err := tx.QueryRow("EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, FORMAT JSON) "+query, args...).Scan(&doc); err != nil {
			panic(fmt.Sprintf("%s: %v", what, err))
		}
		var top []struct{ Plan map[string]any }
		if err := json.Unmarshal(doc, &top); err != nil {
			panic(err)
		}
		var walk func(map[string]any)
		walk = func(node map[string]any) {
			if _, ok := node["Relation Name"].(string); ok {
				actual, _ := node["Actual Rows"].(float64)
				loops, _ := node["Actual Loops"].(float64)
				removed, _ := node["Rows Removed by Filter"].(float64)
				total[what] += (actual + removed) * loops
			}
			if kids, ok := node["Plans"].([]any); ok {
				for _, k := range kids {
					if m, ok := k.(map[string]any); ok {
						walk(m)
					}
				}
			}
		}
		for _, p := range top {
			walk(p.Plan)
		}
	}
}

// expOpNoise puts n rows the run has nothing to do with in each permanent table the expansion reads: references of every role (to objects
// and links that are not there), links of the two link types that hold an end to one, and raw records.
func expOpNoise(t *testing.T, s *pgingestrig.RdfSetup, n int) {
	t.Helper()
	k, src, ds := s.Ref.KGNo, s.Ref.SrcNo, s.RdfNo("ds_s")
	for _, role := range []int16{pgschema.RefRoleIdentity, pgschema.RefRoleLinkFrom, pgschema.RefRoleLinkTo, pgschema.RefRoleClaim} {
		hash := "decode(md5('n' || i), 'hex')"
		if role == pgschema.RefRoleIdentity {
			hash = "NULL"
		}
		s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, lookup_hash, target_no, state, retirable)
			SELECT $1, $2, 'N' || i, %d, 0, 0, %s, 1000000 + i, 0, true FROM generate_series(1, %d) i`, k, role, hash, n), src, ds)
	}
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".link (link_no, ref, type_no, src, dst, grade, basis, content_hash, row_hash, seq_from)
		SELECT 2000000 + i, 'noise-' || i, CASE WHEN i %% 2 = 0 THEN %d ELSE %d END, 3000000 + i, 4000000 + i, 'declared', 'declared', '\x00', '\x00', 1
		FROM generate_series(1, %d) i`, k, pgingestrig.ExpTypeFromOne, pgingestrig.ExpTypeToOne, n))
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO %s (src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate) SELECT $1, $2, 'N' || i, '\x00', '{x}', 0, 1, 0
		FROM generate_series(1, %d) i`, pgingestrig.PgiTable(s.Ref, pgschema.TableRawRecord), n), src, ds)
	for _, table := range []string{fmt.Sprintf(`"s_%d"."%s"`, k, pgschema.TableRecordRef), fmt.Sprintf(`"s_%d"."%s"`, k, pgschema.TableLink), pgingestrig.PgiTable(s.Ref, pgschema.TableRawRecord)} {
		s.E.Exec(t, "ANALYZE "+table)
	}
}

// expOpRead is the rows each statement read, in a unit that holds every record, and the records of the run when the expansion is done.
func expOpRead(t *testing.T, m int) (map[string]float64, int) {
	t.Helper()
	s, l := pgingestrig.ExpShared(t, m)
	expOpNoise(t, s, expOpUnrelated)
	total := map[string]float64{}
	s.E.St.ExpTest = &pgingest.ExpHook{Seen: expOpReadsInto(total)}
	if _, err := ingest.RunExpand(s.E.Ctx, s.E.St, l, ingest.ExpandStart{Rows: 100 * m, Cards: pgingestrig.ExpCards(), Feeds: pgingestrig.ExpFeeds(s)}); err != nil {
		t.Fatal(err)
	}
	return total, s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_record`, s.Ref.KGNo))
}

// [REQ-899] [REQ-983]
func TestExpWhatTheStatementsReadInThePlanTheServerChoosesGoesWithTheRecordsAndNotWithTheRestOfTheKG(t *testing.T) {
	small, records := expOpRead(t, expOpShared)
	big, bigRecords := expOpRead(t, 3*expOpShared)
	for _, what := range expSharedWhats {
		a, b := small[what], big[what]
		t.Logf("%s: %d records %.0f rows, %d records %.0f rows", what, records, a, bigRecords, b)
		if a == 0 || b == 0 {
			t.Errorf("%s: the hook saw no rows read (%.0f, %.0f)", what, a, b)
			continue
		}
		// a few rows a record, whatever the KG holds besides: not the rows of a whole table, nor what many records share once for each
		if a > 3*float64(records) || b > 3*float64(bigRecords) {
			t.Errorf("%s: read %.0f rows for %d records and %.0f for %d: more than three a record", what, a, records, b, bigRecords)
		}
		if b > 3.4*a {
			t.Errorf("%s: %.0f rows for %d records that share what is read and %.0f for three times as many", what, a, expOpShared, b)
		}
	}
}
