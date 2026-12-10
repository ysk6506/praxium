package pgstore

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	goslices "slices"
	"testing"
)

func igrSource(t *testing.T, admin *sql.DB, kg, source string) int {
	t.Helper()
	var no int
	if err := admin.QueryRowContext(context.Background(),
		`INSERT INTO source_state (kg_id, source_id) VALUES ($1, $2) RETURNING src_no`, kg, source).Scan(&no); err != nil {
		t.Fatal(err)
	}
	return no
}

func igrRun(admin *sql.DB, kg string, src int, stage string) error {
	ended := "NULL"
	if goslices.Contains(pgschema.RunOver(), stage) {
		ended = "now()"
	}
	class := "NULL"
	if stage == pgschema.RunFailed {
		class = "'" + pgschema.EndClassTransient + "'"
	}
	_, err := admin.ExecContext(context.Background(),
		fmt.Sprintf(`INSERT INTO sync_run (kg_id, src_no, stage, ended_at, end_class) VALUES ($1, $2, $3, %s, %s)`, ended, class), kg, src, stage)
	return err
}
