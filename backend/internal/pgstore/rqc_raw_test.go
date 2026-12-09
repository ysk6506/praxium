package pgstore

import (
	"database/sql"
	"testing"

	"github.com/lib/pq"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The raw records of the sources are for the ingestion only: no role of a grade reads them or the tables of the ingestion around them,
// and no query schema has a view of them. The helpers of this file start with rqc.

// [REQ-647]
func TestRqcNoGradeRoleReadsTheRawRecordsOrTheTablesOfTheIngestionOfAKG(t *testing.T) {
	w := qscOpen(t)
	tables := pgschema.IngestTables()
	if len(tables) == 0 {
		t.Fatal("the KG has no tables of the ingestion")
	}
	for _, grade := range qscGrades {
		for _, table := range tables {
			w.as(t, grade, false, func(tx *sql.Tx) {
				_, err := tx.Exec("SELECT 1 FROM " + pgschema.Qualified(w.schema, table) + " LIMIT 1")
				if pe, ok := err.(*pq.Error); !ok || pe.Code != "42501" {
					t.Errorf("%s reads %s: %v (want permission denied)", grade, table, err)
				}
			})
		}
	}
	for _, grade := range qscGrades {
		schema := pgschema.QuerySchemaName(w.no, grade, false)
		for _, table := range tables {
			if n := sxInt(t, w.admin, `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2`, schema, table); n != 0 {
				t.Errorf("the query schema of %s has %s", grade, table)
			}
		}
	}
}
