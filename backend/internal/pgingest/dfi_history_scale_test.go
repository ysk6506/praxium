package pgingest

import (
	"fmt"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// dfiHistory is a world of a history of m merges the run has nothing to do with: each merged object is retired into one of the KG, and
// the copy of the keys has the representative record of each.
func dfiHistory(t *testing.T, m int) *dfiFix {
	t.Helper()
	f := dfiNewFix(t, false)
	into := f.dfiObj(t, "r-into", f.m.rack, "kg")
	e, k := f.s.e, f.s.ref.KGNo
	hash := "substring(sha256(convert_to('old ' || i, 'UTF8')) from 1 for 16)"
	e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".object (obj_no, ref, type_no, name, min_grade, seq_from, retired_seq) SELECT 1000 + i, 'o-' || i, %d, 'o-' || i, 0, 1, 1 FROM generate_series(1, $1) i`, k, f.m.rack), m)
	e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".identity_event (change_seq, ord, event_kind, retired_obj_no, into_obj_no, rep_hash, rep_feed) SELECT 1, i, 'merge', 1000 + i, $2, %s, 0 FROM generate_series(1, $1) i`, k, hash), m, into)
	e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_key (src_no, dataset_no, key, feed_no, key_ord, type_no, sig_hash, ctx_no, rec_hash) SELECT $2, $3, 'old ' || i, 0, 0, %d, %s, 0, %s FROM generate_series(1, $1) i`,
		k, f.m.rack, hash, hash), m, f.s.ref.SrcNo, f.s.rdfNo("ds_sv"))
	dfiAnalyze(f, t)
	for _, table := range []string{pgschema.TableIdentityEvent, pgschema.TableRecordKey} {
		e.exec(t, fmt.Sprintf(`ANALYZE "s_%d"."%s"`, k, table))
	}
	return f
}

// The old ids a run looks at are the ones it can have changed (ADR-0266 decision 10): a merge of an earlier run whose record the run
// does not read is not looked up again.
//
// [REQ-969]
func TestDfiTheOldIdsOfTheHistoryTheRunDoesNotTouchAreNotLookedUpAgain(t *testing.T) {
	const what = "tell the old ids that would lose their way"
	for _, m := range []int{600, 1800} {
		f := dfiHistory(t, m)
		p := &idnPlans{most: map[string]*idnRead{}}
		f.s.e.st.diffSeen = rclOperatingPlan(p)
		dfiDo(f.s, t, f.l, 0, 0)
		f.s.e.st.diffSeen = nil
		read := p.most[what]
		if read == nil {
			t.Fatalf("%q did not run", what)
		}
		if n := read.rows[pgschema.TableRecordKey]; n != 0 {
			t.Errorf("%d old merges: %q read %.0f rows of the copy of the keys", m, what, n)
		}
	}
}
