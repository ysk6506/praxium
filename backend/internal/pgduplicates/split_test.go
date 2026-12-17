package pgduplicates_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
)

// [REQ-1934]
// Of a chain of merges (b is merged into a, then a into c) the split of the first one gives b the lines of the index it brought, which c holds by then, and the split of the
// second gives a its own: every object has the lines it had before, and the lines of the records of the objects that held them are marked as starting records.
func TestASplitOfAChainOfMergesGivesEachObjectItsLinesBack(t *testing.T) {
	r := newRig(t)
	a, b, c := r.bySerial("SN-1", "192.0.2.10"), r.byName("srv-1.example.test", "192.0.2.11"), r.bySerial("SN-3", "192.0.2.12")
	r.apply(a, b, c)
	aid, _ := graph.NewObjectID(a.Type, a.Key)
	bid, _ := graph.NewObjectID(b.Type, b.Key)
	cid, _ := graph.NewObjectID(c.Type, c.Key)
	if err := r.app.Release(r.ctx, r.lease); err != nil {
		t.Fatal(err)
	}
	rows, store := &duplicates.StaticDecisions{}, newDupStore(r)
	job := r.job(rows, store)
	server, _ := r.fx.Reg.ObjectTypeByName("PhysicalServer")
	row := func(survivor, absorbed graph.ObjectID, verdict string) duplicates.Decision {
		x, y := duplicates.Pair(survivor, absorbed)
		return duplicates.Decision{TypeID: server.ID.String(), TypeName: "PhysicalServer", Row: duplicates.ExceptionRow{Pair: []string{x.String(), y.String()}, Verdict: verdict, Survivor: survivor.String(), Reason: "one chassis"}}
	}
	rows.Set(row(aid, bid, "same"))
	if sum, err := job.Pass(r.ctx, r.kg.ID); err != nil || sum.Merged != 1 {
		t.Fatalf("merge of b: %+v %v", sum, err)
	}
	rows.Set(row(aid, bid, "same"), row(cid, aid, "same"))
	if sum, err := job.Pass(r.ctx, r.kg.ID); err != nil || sum.Merged != 1 {
		t.Fatalf("merge of a: %+v %v", sum, err)
	}
	if r.keysOf(cid.String()) != 3 || r.keysOf(aid.String()) != 0 || r.keysOf(bid.String()) != 0 {
		t.Fatalf("the index after the chain: c %d, a %d, b %d lines", r.keysOf(cid.String()), r.keysOf(aid.String()), r.keysOf(bid.String()))
	}
	rows.Set(row(aid, bid, "different"), row(cid, aid, "same"))
	if sum, err := job.Pass(r.ctx, r.kg.ID); err != nil || sum.Split != 1 {
		t.Fatalf("split of b: %+v %v", sum, err)
	}
	if r.keysOf(cid.String()) != 2 || r.keysOf(aid.String()) != 0 || r.keysOf(bid.String()) != 1 {
		t.Fatalf("the index after the split of b: c %d, a %d, b %d lines", r.keysOf(cid.String()), r.keysOf(aid.String()), r.keysOf(bid.String()))
	}
	rows.Set(row(aid, bid, "different"), row(cid, aid, "different"))
	if sum, err := job.Pass(r.ctx, r.kg.ID); err != nil || sum.Split != 1 {
		t.Fatalf("split of a: %+v %v", sum, err)
	}
	if r.keysOf(cid.String()) != 1 || r.keysOf(aid.String()) != 1 || r.keysOf(bid.String()) != 1 {
		t.Fatalf("the index after the split of a: c %d, a %d, b %d lines", r.keysOf(cid.String()), r.keysOf(aid.String()), r.keysOf(bid.String()))
	}
}
