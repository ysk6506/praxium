package pgsource

import (
	"reflect"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-124] A dataset read after a cursor gives only the rows whose cursor column is past it, in the pages of its key, and the rows without a
// key count by the same condition.
func TestPgsReadsOnlyTheRowsAfterTheCursor(t *testing.T) {
	r := pgsNewRig(t)
	r.exec(`CREATE TABLE items (id int, changed timestamptz, rev bigint, name text)`)
	r.exec(`INSERT INTO items SELECT i, '2026-01-01T00:00:00Z'::timestamptz + (i || ' hours')::interval, i * 10, 'n' || i FROM generate_series(1,12) i`)
	r.exec(`INSERT INTO items VALUES (NULL, '2026-01-01T20:00:00Z', 500, 'no key late'), (NULL, '2026-01-01T00:30:00Z', 5, 'no key early')`)
	byTime := pgsDS("ds_items", pgsTable("items")+`,"receive_mode":"incremental","incremental":{"cursor":"changed"}`, "id", "id", "changed", "name")
	rd, ds := r.one(byTime, "")

	whole := pgsRead(rd, ds, ingest.PageOptions{MaxRows: 5})
	if whole.err != nil || len(whole.rows()) != 12 || len(whole.pages[len(whole.pages)-1].End.Reason) != 0 || !whole.pages[len(whole.pages)-1].End.Complete {
		t.Fatalf("without a value to read after, every row is read and the dataset is whole: %v %d", whole.err, len(whole.rows()))
	}

	after := pgsRead(rd, ds, ingest.PageOptions{MaxRows: 3, Since: "2026-01-01T09:00:00Z"})
	if after.err != nil {
		t.Fatal(after.err)
	}
	if want := []string{"10", "11", "12"}; !reflect.DeepEqual(after.keys(), want) {
		t.Fatalf("the rows past 09:00 in the order of the key: %v, want %v", after.keys(), want)
	}
	unreadable := 0
	for _, pg := range after.pages {
		unreadable += len(pg.Unreadable)
	}
	if unreadable != 1 {
		t.Fatalf("of the two rows without a key only the late one is past the cursor: %d", unreadable)
	}

	byNumber := pgsDS("ds_rev", pgsTable("items")+`,"receive_mode":"incremental","incremental":{"cursor":"rev","kind":"number"}`, "id", "id", "rev", "name")
	rd2, ds2 := r.one(byNumber, "")
	more := pgsRead(rd2, ds2, ingest.PageOptions{MaxRows: 100, Since: "100"})
	if more.err != nil || !reflect.DeepEqual(more.keys(), []string{"11", "12"}) {
		t.Fatalf("a number cursor: %v %v", more.keys(), more.err)
	}
	if row := more.rows()[0]; row.Fields["rev"] != "110" {
		t.Fatalf("the cursor column is a column of the row, the intake follows its value: %+v", row.Fields)
	}
}

// [REQ-124] A cursor column that is not a time or a number of the source is refused with a reason, before a row is read.
func TestPgsRefusesACursorColumnOfTheWrongType(t *testing.T) {
	r := pgsNewRig(t)
	r.exec(`CREATE TABLE items (id int PRIMARY KEY, changed text)`)
	ds := pgsDS("ds_items", pgsTable("items")+`,"receive_mode":"incremental","incremental":{"cursor":"changed"}`, "id", "id", "changed")
	res := r.read(ds, ingest.PageOptions{MaxRows: 5})
	if res.err == nil {
		t.Fatal("a text column is no cursor")
	}
}
