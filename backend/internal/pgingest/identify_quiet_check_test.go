package pgingest

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The check of the records a range leaves out (identify_quiet.go): the marking and the widening, the two statements of follow, are run for them too, in the same
// transaction and undone after, and they must find nothing. A change of one of the two that follows a neighbour of another kind, without the same change of the
// condition that leaves records out, fails here.

// qtcSeen is what the check saw of a run of the test.
type qtcSeen struct{ quiet, followed int }

// qtcCounts are the marks and the records of the run.
func qtcCounts(ctx context.Context, r *identRun, tx *sql.Tx) (marks, records int, err error) {
	err = tx.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM "+r.t(pgschema.TableCalcXKey)+"), (SELECT count(*) FROM "+r.t(pgschema.TableCalcRecord)+")").Scan(&marks, &records)
	return marks, records, err
}

// qtcCheck is the hook of Store.identFollowed.
func qtcCheck(t *testing.T, seen *qtcSeen) identFollowed {
	return func(ctx context.Context, r *identRun, tx *sql.Tx, lo, hi int64, rids string) error {
		if rids != "{}" {
			seen.followed += strings.Count(rids, ",") + 1
		}
		var quiet string
		var n int
		err := tx.QueryRowContext(ctx, "SELECT '{' || COALESCE(string_agg(rid::text, ',' ORDER BY rid), '') || '}', count(*) FROM "+r.t(pgschema.TableCalcRecord)+
			" WHERE rid > $1 AND rid <= $2 AND NOT rid = ANY($3::text::bigint[])", lo, hi, rids).Scan(&quiet, &n)
		if err != nil || n == 0 {
			return err
		}
		seen.quiet += n
		marks, records, err := qtcCounts(ctx, r, tx)
		if err != nil {
			return err
		}
		widened, seeded := r.st.Widened, r.st.Counts.Seeded
		if _, err := tx.ExecContext(ctx, "SAVEPOINT qtc"); err != nil {
			return err
		}
		if err := r.follow(ctx, tx, quiet); err != nil {
			return err
		}
		marksAfter, recordsAfter, err := qtcCounts(ctx, r, tx)
		if err != nil {
			return err
		}
		if marksAfter != marks || recordsAfter != records {
			var keys string
			if err := tx.QueryRowContext(ctx, "SELECT string_agg(src_no || '/' || dataset_no || '/' || key, ' ' ORDER BY rid) FROM "+r.t(pgschema.TableCalcRecord)+
				" WHERE rid = ANY($1::text::bigint[])", quiet).Scan(&keys); err != nil {
				return err
			}
			t.Errorf("records that were left out reach %d marks and %d records; left out were %s", marksAfter-marks, recordsAfter-records, keys)
		}
		r.st.Widened, r.st.Counts.Seeded = widened, seeded
		_, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT qtc")
		return err
	}
}

// qtcSteps are the reads of two datasets that share their natural keys, with rows that change their keys in every way a record can be near another or be alone.
func qtcSteps() []pgiTexts {
	text := func(a, b []string) pgiTexts {
		return pgiTexts{"ds_a": idnMoreTexts(a, true), "ds_b": "asset_id,serial,manufacturer,uuid\n" + idnJoin(b...)}
	}
	a := []string{"k1,sn1,Zorvane,u1,aa:01", "k2,sn2,Zorvane,u2,aa:02", "k3,sn3,Zorvane,u3,aa:03", "k4,sn4,Zorvane,u4,aa:04", "k5,sn5,Zorvane,u5,aa:05", "k6,sn6,Zorvane,u6,aa:06"}
	b := []string{"k1,sn11,Zorvane,u11", "k2,sn12,Zorvane,u12", "k5,sn5,Zorvane,u15", "k7,sn4,Zorvane,u7", "k8,sn8,Zorvane,u8"}
	// alone: k1 changes both keys, k2 one of them, b/k8 both; near: k3 takes the serial of k4, b/k7 leaves it, b/k5 leaves the object it shares with a/k5
	a2 := []string{"k1,sn1n,Zorvane,u1n,aa:01", "k2,sn2n,Zorvane,u2,aa:02", "k3,sn4,Zorvane,u3,aa:03", a[3], a[4], a[5], "k9,sn9,Zorvane,u9,aa:09"}
	b2 := []string{b[0], b[1], "k5,sn15,Zorvane,u15", "k7,sn7,Zorvane,u7", "k8,sn8n,Zorvane,u8n"}
	// a claim changes alone (aa:02 to one nobody has), and k6 takes a claim another holds
	a3 := []string{"k1,sn1,Zorvane,u1n,aa:01", "k2,sn2n,Zorvane,u2,bb:02", a2[2], a2[3], a2[4], "k6,sn6,Zorvane,u6,aa:04", a2[6]}
	// records that are gone: one alone (k2) and one that shares an object (b/k2 stays, a/k3 goes)
	a4 := []string{a3[0], a3[3], a3[4], a3[5], a3[6]}
	return []pgiTexts{text(a, b), text(a2, b2), text(a3, b2), text(a4, b2), text(a4, b2), text(a4, b2)}
}

// [REQ-882] [REQ-642]
func TestIdnTheRecordsARangeLeavesOutReachNothing(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, idnMoreSource, idnMoreMapping))
	v := flwServerOf(s, t, "server-a", nil)
	seen := &qtcSeen{}
	s.e.st.identFollowed = qtcCheck(t, seen)
	defer func() { s.e.st.identFollowed = nil }()
	for n, texts := range qtcSteps() {
		flwWhole(v, t, texts, rdfT0.Add(time.Duration(n)*13*time.Hour))
	}
	// the check says nothing when no record was left out, or none was followed
	if seen.quiet < 3 || seen.followed < 3 {
		t.Fatalf("the world does not put the condition to the test: %s", fmt.Sprintf("%+v", *seen))
	}
}
