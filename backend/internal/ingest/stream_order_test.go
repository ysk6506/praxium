package ingest_test

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-1291]
// The events a run applies are read in the order they were seen, so that of two events of one record the one seen later is the row, whichever came first;
// events with the same time (or none) keep the order they came in.
func TestStmEventsAreReadInTheOrderTheyWereSeen(t *testing.T) {
	ds := ingest.Dataset{ID: "d", NaturalKey: []string{"id"}, Columns: []ingest.Column{{Name: "id"}, {Name: "v"}}}
	t0 := time.Date(2031, 3, 1, 9, 0, 0, 0, time.UTC)
	rec := func(v string) map[string]any { return map[string]any{"id": "a", "v": v} }
	r := ingest.NewEventReader([]ingest.ChangeEvent{
		{ID: "late", Dataset: "d", Record: rec("new"), Observed: t0.Add(10 * time.Second)},
		{ID: "early", Dataset: "d", Record: rec("old"), Observed: t0},
	})
	var rows []ingest.Row
	for p, err := range r.ReadPages(context.Background(), "s", ds, ingest.PageOptions{}) {
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, p.Rows...)
	}
	if len(rows) != 1 || rows[0].Fields["v"] != "new" {
		t.Fatalf("the row of a record seen twice is the one seen later: %+v", rows)
	}
}
