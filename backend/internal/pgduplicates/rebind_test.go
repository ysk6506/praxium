package pgduplicates_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The records that stood under the absorbed object stand under the survivor after a merge (ADR-0264 decision 9), and the work is done once. Every helper the tests add starts
// with rbd. The data is made up.

// rbdTargets are the numbers of the objects the references of the records name, as "key/role>number", sorted.
func (r *rig) rbdTargets() map[string]int64 {
	r.t.Helper()
	rows, err := r.db.QueryContext(r.ctx, `SELECT key || '/' || role, target_no FROM `+pgschema.Qualified(r.cmvSchema(), pgschema.TableRecordRef)+` ORDER BY 1`)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int64{}
	for rows.Next() {
		var k string
		var n int64
		if err := rows.Scan(&k, &n); err != nil {
			r.t.Fatal(err)
		}
		out[k] = n
	}
	return out
}

func (r *rig) rbdObjNo(id graph.ObjectID) int64 {
	r.t.Helper()
	var no int64
	if err := r.db.QueryRowContext(r.ctx, `SELECT obj_no FROM `+pgschema.Qualified(r.cmvSchema(), pgschema.TableObject)+` WHERE ref = $1`, id.String()).Scan(&no); err != nil {
		r.t.Fatal(err)
	}
	return no
}

// [REQ-1996]
func TestAMergeGivesTheSurvivorTheRecordsOfTheAbsorbedObjectOnceAndAnEarlierMergeIsMended(t *testing.T) {
	r := newRig(t)
	a, b := r.bySerial("SN-1", "192.0.2.10"), r.byName("srv-1.example.test", "192.0.2.11")
	r.apply(a, b)
	aid, _ := graph.NewObjectID(a.Type, a.Key)
	bid, _ := graph.NewObjectID(b.Type, b.Key)
	aNo, bNo := r.rbdObjNo(aid), r.rbdObjNo(bid)
	ref := pgschema.Qualified(r.cmvSchema(), pgschema.TableRecordRef)
	// the records of a source: one under each object, the claim of the one under b, and one that names an object that is neither
	for _, row := range []struct {
		key  string
		role int16
		sub  int
		to   int64
	}{{"k1", pgschema.RefRoleIdentity, 0, aNo}, {"k2", pgschema.RefRoleIdentity, 0, bNo}, {"k2", pgschema.RefRoleClaim, 1, bNo}, {"k3", pgschema.RefRoleIdentity, 0, bNo + 1000}} {
		if _, err := r.db.ExecContext(r.ctx, `INSERT INTO `+ref+` (src_no, dataset_no, key, role, def_no, sub, target_no, state) VALUES (1, 1, $1, $2, 0, $3, $4, $5)`,
			row.key, row.role, row.sub, row.to, pgschema.RefResolved); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.app.Release(r.ctx, r.lease); err != nil {
		t.Fatal(err)
	}
	rows, store := &duplicates.StaticDecisions{}, newDupStore(r)
	job := r.job(rows, store)
	server, _ := r.fx.Reg.ObjectTypeByName("PhysicalServer")
	x, y := duplicates.Pair(aid, bid)
	rows.Set(duplicates.Decision{TypeID: server.ID.String(), TypeName: "PhysicalServer", Row: duplicates.ExceptionRow{Pair: []string{x.String(), y.String()}, Verdict: "same", Survivor: aid.String(), Reason: "one chassis"}})
	if sum, err := job.Pass(r.ctx, r.kg.ID); err != nil || sum.Merged != 1 {
		t.Fatalf("merge: %+v %v", sum, err)
	}
	want := map[string]int64{"k1/1": aNo, "k2/1": aNo, "k2/4": aNo, "k3/1": bNo + 1000}
	for k, n := range want {
		if got := r.rbdTargets()[k]; got != n {
			t.Errorf("after the merge %s names %d, wanted %d", k, got, n)
		}
	}
	recs, _ := store.Records(r.ctx, r.kg.ID)
	if len(recs) != 1 || !recs[0].Rebound {
		t.Fatalf("the record of the merge does not say the records were given: %+v", recs)
	}
	// a merge of an earlier release: the mark is not there and the records of the absorbed object are where they were
	if _, err := r.db.ExecContext(r.ctx, `UPDATE `+ref+` SET target_no = $1 WHERE key = 'k2'`, bNo); err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.ExecContext(r.ctx, `UPDATE dup_merge SET rebound = NULL WHERE kg_id = $1`, r.kg.ID.String()); err != nil {
		t.Fatal(err)
	}
	recs, _ = store.Records(r.ctx, r.kg.ID)
	if recs[0].Rebound {
		t.Fatal("the mark is still read as made")
	}
	if n, err := store.Rebind(r.ctx, r.kg.ID, recs[0]); err != nil || n != 1 {
		t.Fatalf("the mend moved %d identity references (%v), wanted 1", n, err)
	}
	for k, n := range want {
		if got := r.rbdTargets()[k]; got != n {
			t.Errorf("after the mend %s names %d, wanted %d", k, got, n)
		}
	}
	// a second call finds the mark and moves nothing, even when a reference names the absorbed object again
	if _, err := r.db.ExecContext(r.ctx, `UPDATE `+ref+` SET target_no = $1 WHERE key = 'k2' AND role = 1`, bNo); err != nil {
		t.Fatal(err)
	}
	recs, _ = store.Records(r.ctx, r.kg.ID)
	if n, err := store.Rebind(r.ctx, r.kg.ID, recs[0]); err != nil || n != 0 {
		t.Errorf("a second mend moved %d references (%v), wanted none", n, err)
	}
}
