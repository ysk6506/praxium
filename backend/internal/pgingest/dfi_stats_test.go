package pgingest

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// What a unit of the print of the difference reads does not depend on when the statistics of the rows of the difference were taken (ADR-0265): the database takes them by itself
// at any moment of a long run, and one that took them while only the first chunk was there plans the digest of a chunk as a read of every row.

// [REQ-2019]
func TestDfiAUnitOfThePrintReadsItsChunkWhenTheStatisticsWereTakenWithOneChunkThere(t *testing.T) {
	const m, size, chunk = 1800, 50, 400
	f := dfiMany(t, m)
	p := &idnPlans{most: map[string]*idnRead{}}
	read := rclOperatingPlan(p)
	units := 0
	f.s.e.st.diffSeen = func(tx *sql.Tx, what, query string, args []any) {
		if what == "number the rows of the difference" {
			units++
			// after the first unit only rows of the first chunk are there
			if units == 2 {
				f.s.e.exec(t, fmt.Sprintf(`ANALYZE "s_%d"."%s"`, f.s.ref.KGNo, pgschema.TableIngestDiff))
			}
		}
		read(tx, what, query, args)
	}
	counts := dfiDo(f.s, t, f.l, size, chunk)
	f.s.e.st.diffSeen = nil
	if counts.Chunks < 2 || units < 2 {
		t.Fatalf("the world has %d chunks and %d units", counts.Chunks, units)
	}
	const digest = "make the digest of a chunk"
	var most float64
	for _, n := range p.most[digest].rows {
		most += n
	}
	if most == 0 || most > chunk {
		t.Errorf("a digest read %.0f rows of a chunk of %d (the difference has %d rows)", most, chunk, counts.Rows)
	}
}
