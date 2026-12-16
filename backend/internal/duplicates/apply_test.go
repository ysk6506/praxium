package duplicates_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

type jobRig struct {
	*world
	rec    *duplicates.Reconciler
	rows   *duplicates.StaticDecisions
	ledger *duplicates.MemLedger
	cands  *duplicates.MemStore
	typeID string
	audits []string
}

func newJobRig(t *testing.T) (*jobRig, graph.ObjectID, graph.ObjectID) {
	t.Helper()
	w, a, b, _, _ := mergeWorld(t, true)
	clock, ids := kernel.NewManualClock(epoch()), kernel.NewRandomIDs(kernel.NewSeededRng(11))
	writer, err := graph.NewApplier(w.store, w.fx.Reg, graph.NewTestKeyProvider("dup-apply"), clock, ids, graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	server, _ := w.fx.Reg.ObjectTypeByName("PhysicalServer")
	j := &jobRig{world: w, rows: &duplicates.StaticDecisions{}, ledger: duplicates.NewMemLedger(), cands: duplicates.NewMemStore(), typeID: server.ID.String()}
	j.rec = &duplicates.Reconciler{Reg: func() *model.Registry { return w.fx.Reg }, Reader: w.store, Writer: writer, Decisions: j.rows, Ledger: j.ledger, Cands: j.cands, Clock: clock,
		Audit: func(event string, _ ...any) { j.audits = append(j.audits, event) }}
	return j, a, b
}

func (j *jobRig) decide(a, b graph.ObjectID, verdict string) {
	x, y := duplicates.Pair(a, b)
	j.rows.Set(duplicates.Decision{TypeID: j.typeID, TypeName: "PhysicalServer", Set: 7,
		Row: duplicates.ExceptionRow{Pair: []string{x.String(), y.String()}, Verdict: verdict, Survivor: a.String(), Reason: "same chassis"}})
}

func (j *jobRig) live(id graph.ObjectID) bool {
	snap, err := j.store.Snapshot(j.ctx, graph.ReadPoint{KG: j.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		j.t.Fatal(err)
	}
	row, ok, _ := snap.Object(j.ctx, id)
	return ok && row.SeqTo == 0
}

// [REQ-1704]
// A pair decided to be the same is merged when the job gets the lease of the KG: while another writer holds it the decision is told as waiting_for_lease, and then the two
// objects are one, the old id is in the identity history, the candidate is decided, the audit says the decision was applied and a pass again does nothing.
func TestADecisionOfSameIsAppliedOnceTheLeaseIsFree(t *testing.T) {
	j, a, b := newJobRig(t)
	j.decide(a, b, duplicates.VerdictSame)
	sum, err := j.rec.Pass(j.ctx, j.kg.ID)
	if err != nil || sum.Waiting != 1 || sum.Merged != 0 || !j.live(b) {
		t.Fatalf("while the lease is held: %+v %v", sum, err)
	}
	if got := j.ledger.Apply(a, b).State; got != duplicates.ApplyWaiting {
		t.Fatalf("the state is %q, want waiting_for_lease", got)
	}
	if err := j.a.Release(j.ctx, j.lease); err != nil {
		t.Fatal(err)
	}
	if sum, err = j.rec.Pass(j.ctx, j.kg.ID); err != nil || sum.Merged != 1 || j.live(b) || !j.live(a) {
		t.Fatalf("after the lease is free: %+v %v", sum, err)
	}
	ap := j.ledger.Apply(a, b)
	if ap.State != duplicates.ApplyApplied || len(ap.Problems) != 1 || ap.Problems[0].Kind != duplicates.ProblemMergeValueDiffers || ap.Problems[0].Grade != "assumed" {
		t.Fatalf("what the merge found: %+v", ap)
	}
	if c, ok, _ := j.cands.Get(j.ctx, j.kg.ID, duplicates.CandidateID(j.typeID, a, b)); !ok || c.State != duplicates.StateDecided || c.Decision != duplicates.VerdictSame {
		t.Fatalf("the candidate follows the definitions: %+v", c)
	}
	if sum, err = j.rec.Pass(j.ctx, j.kg.ID); err != nil || sum.Merged != 0 || sum.Split != 0 {
		t.Fatalf("a pass again: %+v %v", sum, err)
	}
	want := map[string]bool{"identity_merge_applied": true, "duplicate_decision_applied": true}
	for _, e := range j.audits {
		delete(want, e)
	}
	if len(want) != 0 {
		t.Fatalf("audit lines %v, missing %v", j.audits, want)
	}
}

// [REQ-1705]
// A pair that was merged and is decided to be different is split: the absorbed object lives again, the identity history keeps both events, the pair stays decided and is not
// raised again; a row that is taken out leaves the merge as it is and the pair is told as merged without a decision, and a row that is gone opens the candidate again.
func TestADecisionOfDifferentSplitsAMergedPairAndARowThatIsGoneLeavesTheMerge(t *testing.T) {
	j, a, b := newJobRig(t)
	if err := j.a.Release(j.ctx, j.lease); err != nil {
		t.Fatal(err)
	}
	j.decide(a, b, duplicates.VerdictSame)
	if _, err := j.rec.Pass(j.ctx, j.kg.ID); err != nil || j.live(b) {
		t.Fatalf("merge: %v", err)
	}
	j.rows.Set()
	if _, err := j.rec.Pass(j.ctx, j.kg.ID); err != nil || j.live(b) || !j.ledger.Undecided(a, b) {
		t.Fatalf("a row taken out does not split: %v undecided=%v", err, j.ledger.Undecided(a, b))
	}
	j.decide(a, b, duplicates.VerdictDifferent)
	sum, err := j.rec.Pass(j.ctx, j.kg.ID)
	if err != nil || sum.Split != 1 || !j.live(b) || !j.live(a) {
		t.Fatalf("split: %+v %v", sum, err)
	}
	snap := j.planner().Snap
	events, _ := snap.IdentityEvents(j.ctx)
	if len(events) != 2 || events[0].Kind != graph.EventMerge || events[1].Kind != graph.EventSplit {
		t.Fatalf("the identity history is not rewound: %+v", events)
	}
	if c, ok, _ := j.cands.Get(j.ctx, j.kg.ID, duplicates.CandidateID(j.typeID, a, b)); !ok || c.Decision != duplicates.VerdictDifferent || c.State != duplicates.StateDecided {
		t.Fatalf("the pair is decided different: %+v", c)
	}
	if sum, err = j.rec.Pass(j.ctx, j.kg.ID); err != nil || sum.Split != 0 || sum.Merged != 0 {
		t.Fatalf("a pass again: %+v %v", sum, err)
	}
	j.rows.Set()
	if _, err := j.rec.Pass(j.ctx, j.kg.ID); err != nil {
		t.Fatal(err)
	}
	if c, ok, _ := j.cands.Get(j.ctx, j.kg.ID, duplicates.CandidateID(j.typeID, a, b)); ok {
		t.Fatalf("a row that is gone opens the pair again: %+v", c)
	}
}

// [REQ-1705]
// A pair that was decided to be different and gains a strong key in common is not raised again as a candidate: the job tells it as decision_contradicted with the name of the
// key and no value, and the pair stays decided.
func TestAPairDecidedDifferentThatGainsAStrongKeyIsToldAsContradicted(t *testing.T) {
	j, a, b := newJobRig(t)
	j.decide(a, b, duplicates.VerdictDifferent)
	if sum, err := j.rec.Pass(j.ctx, j.kg.ID); err != nil || sum.Contradicted != 0 {
		t.Fatalf("before the keys meet: %+v %v", sum, err)
	}
	other := j.byName("srv-1.example.test", "192.0.2.11")
	other.Attrs[j.attrNo("pr.serialized.manufacturer")] = j.str("ACME")
	other.Attrs[j.attrNo("pr.serialized.serial_number")] = j.str("SN-1")
	j.apply(other)
	sum, err := j.rec.Pass(j.ctx, j.kg.ID)
	if err != nil || sum.Contradicted != 1 {
		t.Fatalf("after the keys meet: %+v %v", sum, err)
	}
	got := j.ledger.Apply(a, b)
	if got.State != duplicates.ApplyContradicted || len(got.Problems) != 1 || got.Problems[0].Kind != duplicates.ProblemDecisionContradicts {
		t.Fatalf("the pair: %+v", got)
	}
	if loc := got.Problems[0].Location; loc != "pr.serialized.manufacturer+pr.serialized.serial_number" {
		t.Fatalf("the problem names the key, not a value: %q", loc)
	}
	if c, ok, _ := j.cands.Get(j.ctx, j.kg.ID, duplicates.CandidateID(j.typeID, a, b)); !ok || c.State != duplicates.StateDecided {
		t.Fatalf("the pair stays decided: %+v", c)
	}
}
