package pgingest

import (
	"fmt"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The parents of the copies of the keys are found again under the objects the run moved records from (ADR-0266). A source with no
// parents has none to find, however many keys the copy has and however many objects moved.
//
// [REQ-986]
func TestStlFindingTheParentsAgainReadsNoKeyOfASourceThatHasNoParents(t *testing.T) {
	const what = "find the parents of the keys under the objects the run moved"
	for _, m := range []int{600, 1800} {
		f := stlWorld(t, m)
		f.s.e.exec(t, f.stlQ(`INSERT INTO {k}.record_key (src_no, dataset_no, key, feed_no, key_ord, type_no, sig_hash, ctx_no, rec_hash)
			SELECT $1, $2, 'k' || lpad(i::text, 7, '0'), 0, 0, 1 + i % 2, substring(sha256(convert_to('s ' || i, 'UTF8')) from 1 for 16), 0,
			substring(sha256(convert_to('r ' || i, 'UTF8')) from 1 for 16) FROM generate_series(1, 3 * $3::int) i`), f.s.ref.SrcNo, f.s.rdfNo("ds_sv"), m)
		f.s.e.exec(t, f.stlQ(`INSERT INTO {k}.calc_move (obj_no, to_no, native) SELECT i, 1000000 + i, true FROM generate_series(1, $1::int) i`), m)
		for _, table := range []string{pgschema.TableRecordKey, pgschema.TableCalcMove} {
			f.s.e.exec(t, fmt.Sprintf(`ANALYZE "s_%d"."%s"`, f.s.ref.KGNo, table))
		}
		p := &idnPlans{most: map[string]*idnRead{}}
		f.s.e.st.stlSeen = rclOperatingPlan(p)
		if _, err := ingest.RunSettle(f.s.e.ctx, f.s.e.st, f.l, stlStart(f.s, stlBucketRows), &stlConfirms{}); err != nil {
			t.Fatal(err)
		}
		f.s.e.st.stlSeen = nil
		read := p.most[what]
		if read == nil {
			t.Fatalf("%q did not run", what)
		}
		// the types the copy has keys of are found one after another by the index, each by one row
		if n := read.rows[pgschema.TableRecordKey]; n > 8 {
			t.Errorf("%d keys and %d objects moved: %q read %.0f rows of the copy of the keys (%v)", 3*m, m, what, n, read.scans)
		}
	}
}
