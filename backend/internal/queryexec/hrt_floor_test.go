package queryexec

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-1462]
// A read pinned under the floor of the history is refused with the floor and the time it was applied at (ADR-0240), for the layers above to tell the caller where the
// history starts; a time that is not kept leaves the time empty and still refuses.
func TestHrtAPinnedReadUnderTheFloorSaysWhereTheHistoryStarts(t *testing.T) {
	w := newWorld(t)
	pin := func(at int64) error {
		_, err := w.exec.Run(context.Background(), Request{Caller: Caller{Account: "svc"}, Path: PathBuiltin, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen,
			SQL: "SELECT count(*) FROM machine", ReadAt: at, Generation: 1})
		return err
	}
	w.run(fmt.Sprintf(`UPDATE %s SET history_floor = 2`, w.tbl(1, "head")))
	xe, ok := pin(1).(*Error)
	if !ok || xe.Reason != ReasonGone || xe.Floor != 2 || !xe.FloorAt.IsZero() {
		t.Fatalf("under the floor with no time kept: %+v", pin(1))
	}
	at := time.Date(2029, 12, 1, 8, 0, 0, 0, time.UTC)
	// the catalog row of the KG (the fixture makes the storage schema of the KG without one) and the row of what the retention did
	id := fxKG(t, 1).String()
	w.run(`INSERT INTO kg_catalog (kg_id, kg_no, name, role, definition_set_hash, created_at) VALUES ('` + id + `', 1, 'hrt', 'production', '\x00', now())`)
	w.run(`INSERT INTO kg_maintenance (kg_id, history_floor_at) VALUES ('` + id + `', '` + at.Format(time.RFC3339) + `')`)
	xe, ok = pin(1).(*Error)
	if !ok || xe.Reason != ReasonGone || xe.Floor != 2 || !xe.FloorAt.Equal(at) {
		t.Fatalf("under the floor: %+v", pin(1))
	}
	if err := pin(2); err != nil {
		t.Errorf("the floor itself is read: %v", err)
	}
}
