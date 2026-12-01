package pgschema_test

import (
	"slices"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// [REQ-714]
// The table beside the record of runs (migration 0011) is keyed by the run and holds what the person asked of it: the safeguards accepted
// and the time a cancel was asked. The names are the ones the record of runs reads it by.
func TestSrqTheTableOfWhatWasAskedOfARunIsKeyedByTheRun(t *testing.T) {
	cols := pgschema.SyncRunRequestColumns()
	if !slices.Equal(cols, []string{"run_no", "accept", "cancel_requested_at"}) || cols[0] != pgschema.ColRunNo {
		t.Errorf("the columns of %s: %v", pgschema.TableSyncRunRequest, cols)
	}
	if pgschema.TableSyncRunRequest != "sync_run_request" || slices.Contains(pgschema.SyncRunColumns(), pgschema.ColCancelAsked) {
		t.Errorf("the requests of a run are not beside its record: %s, %v", pgschema.TableSyncRunRequest, pgschema.SyncRunColumns())
	}
}
