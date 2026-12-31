package pgduplicates_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgduplicates"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// [REQ-1705]
// The survivor of an old id is read from the identity history by a point lookup: a merge the database applied is followed, a split stops it, and a read pinned to a
// change number before the merge does not know it.
func TestTheSurvivorOfAnOldIDComesFromTheLedgerAndASplitEndsIt(t *testing.T) {
	r := newRig(t)
	a, b := r.bySerial("SN-1", "192.0.2.10"), r.byName("srv-1.example.test", "192.0.2.11")
	r.apply(a, b)
	aid, _ := graph.NewObjectID(a.Type, a.Key)
	bid, _ := graph.NewObjectID(b.Type, b.Key)
	if err := r.app.Release(r.ctx, r.lease); err != nil {
		t.Fatal(err)
	}
	rows, store := &duplicates.StaticDecisions{}, newDupStore(r)
	job := r.job(rows, store)
	server, _ := r.fx.Reg.ObjectTypeByName("PhysicalServer")
	x, y := duplicates.Pair(aid, bid)
	row := func(verdict string) duplicates.Decision {
		return duplicates.Decision{TypeID: server.ID.String(), TypeName: "PhysicalServer", Row: duplicates.ExceptionRow{Pair: []string{x.String(), y.String()}, Verdict: verdict, Survivor: aid.String(), Reason: "one chassis"}}
	}
	rows.Set(row("same"))
	if sum, err := job.Pass(r.ctx, r.kg.ID); err != nil || sum.Merged != 1 {
		t.Fatalf("merge: %+v %v", sum, err)
	}
	recs, _ := store.Records(r.ctx, r.kg.ID)
	if len(recs) != 1 {
		t.Fatalf("the ledger: %+v", recs)
	}
	got, err := store.SurvivorsOf(r.ctx, r.kg.ID, []string{bid.String(), aid.String()}, 0)
	if err != nil || len(got) != 1 || got[bid.String()] != aid.String() {
		t.Fatalf("the old id of the absorbed object stands for the survivor, the survivor for nothing: %v %v", got, err)
	}
	if early, err := store.SurvivorsOf(r.ctx, r.kg.ID, []string{bid.String()}, recs[0].MergeSeq-1); err != nil || len(early) != 0 {
		t.Fatalf("a read before the merge does not know it: %v %v", early, err)
	}
	if now, err := store.SurvivorsOf(r.ctx, r.kg.ID, []string{bid.String()}, recs[0].MergeSeq); err != nil || len(now) != 1 {
		t.Fatalf("a read at the merge knows it: %v %v", now, err)
	}
	rows.Set(row("different"))
	if sum, err := job.Pass(r.ctx, r.kg.ID); err != nil || sum.Split != 1 {
		t.Fatalf("split: %+v %v", sum, err)
	}
	if split, err := store.SurvivorsOf(r.ctx, r.kg.ID, []string{bid.String()}, 0); err != nil || len(split) != 0 {
		t.Fatalf("a split pair no longer resolves: %v %v", split, err)
	}
}

// [REQ-1705]
// Asking for an id the identity history has no merge of is a lookup by the index of the history, whatever its size: the plan reads the objects and the events by an index
// and never scans a table, with no switch of the planner turned off to make it so.
func TestTheLookupOfOldIDsUsesTheKeyOfTheLedgerAndNeverScansIt(t *testing.T) {
	r := newRig(t)
	var no int64
	if err := r.db.QueryRowContext(r.ctx, `SELECT kg_no FROM kg_catalog WHERE kg_id = $1`, r.kg.ID.String()).Scan(&no); err != nil {
		t.Fatal(err)
	}
	schema := pgschema.SchemaName(no)
	object, events := pgschema.Qualified(schema, pgschema.TableObject), pgschema.Qualified(schema, pgschema.TableIdentityEvent)
	for _, statement := range []string{
		`INSERT INTO ` + object + ` (obj_no, ref, type_no, name, min_grade, seq_from) SELECT g, 'obj_a' || g, 1, 'a', 0, 1 FROM generate_series(1000000, 1020000) g`,
		`INSERT INTO ` + object + ` (obj_no, ref, type_no, name, min_grade, seq_from) SELECT g + 1000000, 'obj_s' || g, 1, 's', 0, 1 FROM generate_series(1000000, 1020000) g`,
		`INSERT INTO ` + events + ` (change_seq, ord, event_kind, retired_obj_no, into_obj_no) SELECT g, 0, 'merge', g, g + 1000000 FROM generate_series(1000000, 1020000) g`,
		`ANALYZE ` + object, `ANALYZE ` + events,
	} {
		if _, err := r.db.ExecContext(r.ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := r.db.BeginTx(r.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	rs, err := tx.QueryContext(r.ctx, `EXPLAIN (COSTS OFF) `+pgduplicates.SurvivorHopSQL(schema), `{obj_a1000007,obj_a1000099,obj_unknown}`, int64(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rs.Close() }()
	var plan strings.Builder
	for rs.Next() {
		var line string
		if err := rs.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line + "\n")
	}
	if p := plan.String(); !strings.Contains(p, "identity_event_retired") || strings.Contains(p, "Seq Scan") {
		t.Fatalf("the lookup of old ids does not use the index of the identity history:\n%s", p)
	}
	got, err := pgduplicates.NewStore(r.pool).SurvivorsOf(r.ctx, r.kg.ID, []string{"obj_a1000007", "obj_nothing"}, 0)
	if err != nil || fmt.Sprint(got) != "map[obj_a1000007:obj_s1000007]" {
		t.Fatalf("the lookup of the ids: %v %v", got, err)
	}
}
