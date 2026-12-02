package memstore

import (
	"fmt"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// mdSet is a made-up effective hash of the definition set number no.
func mdSet(no int64) kernel.Hash { return kernel.HashBytes(fmt.Appendf(nil, "memstore set D-%d", no)) }

// mdMove asks to move the KG of r to the set no under the lease of r.
func mdMove(r *rig, no int64) graph.AdoptRequest {
	return graph.AdoptRequest{KG: r.kg.ID, Lease: r.lease, SetNo: no, SetHash: mdSet(no), ModelHash: r.fx.Reg.Hash(),
		Cause: graph.DefinitionsFollow, Now: r.clock.Now()}
}

// mdSeen is what a reader sees of the definitions of the KG of r in s: the hash of GetKG and the record.
func mdSeen(t *testing.T, r *rig, s *Store) string {
	t.Helper()
	kg, err := s.GetKG(r.ctx, r.kg.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	evs, err := s.DefinitionEvents(r.ctx, r.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%s %+v", kg.DefinitionSetHash, evs)
}

// The record of the definitions is written to the journal before memory and comes back from the log, from a snapshot,
// and from a snapshot with the log after it; a store opened again refuses a lease to the set the KG left.
// [REQ-788] [REQ-789]
func TestTheRecordOfDefinitionsComesBackFromTheJournal(t *testing.T) {
	for _, limit := range []int64{0, 1, 3000} {
		r := newJRig(t, Options{CheckpointBytes: limit}, 0)
		r.apply(r.fx.World(1, 1, 1))
		if _, err := r.s.AdoptDefinitions(r.ctx, mdMove(r.rig, 2)); err != nil {
			t.Fatal(err)
		}
		r.apply(r.fx.World(1, 1, 2))
		if _, err := r.a.Restore(r.ctx, r.kg.ID, 1); err != nil {
			t.Fatal(err)
		}
		accept := mdMove(r.rig, 3)
		accept.Cause = graph.DefinitionsAccept
		if _, err := r.s.AdoptDefinitions(r.ctx, accept); err != nil {
			t.Fatal(err)
		}
		want := mdSeen(t, r.rig, r.s)
		if want != fmt.Sprintf("%s %+v", mdSet(3), []graph.DefinitionEvent{
			{Ordinal: 1, SetNo: 2, SetHash: mdSet(2), ModelHash: r.fx.Reg.Hash(), FromSeq: 2, Generation: 1, Cause: graph.DefinitionsFollow, At: r.clock.Now()},
			{Ordinal: 2, SetNo: 3, SetHash: mdSet(3), ModelHash: r.fx.Reg.Hash(), FromSeq: 2, Generation: 2, Cause: graph.DefinitionsAccept, At: r.clock.Now()},
		}) {
			t.Fatalf("checkpoint at %d: the record is %s", limit, want)
		}
		again := r.j.reopen(t, Options{CheckpointBytes: limit})
		if got := mdSeen(t, r.rig, again); got != want {
			t.Errorf("checkpoint at %d: the store opened again has %s, wanted %s", limit, got, want)
		}
		_, err := again.AcquireLease(r.ctx, graph.LeaseRequest{KG: r.kg.ID, Owner: "md-other", Semantic: 1, TTL: time.Minute,
			Now: r.clock.Now().Add(time.Hour), DefinitionSetHash: mdSet(2)})
		wantCode(t, "a lease for the set the KG left", err, graph.CodeLeaseDefinitionsDiffer)
		if err := again.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// A journal written before the record of definitions existed has no such record and no such part of a snapshot: the
// store opens it and its KGs write with what they were made with, from the log and from a snapshot.
// [REQ-788]
func TestAJournalWithoutTheRecordOfDefinitionsOpensAsBefore(t *testing.T) {
	r := newJRig(t, Options{}, 0)
	r.apply(r.fx.World(1, 1, 1))
	log := &memJournal{records: r.j.records, failAfter: -1}
	// a store that never moved the definitions writes no part for them: its snapshot has the form of the builds before
	if err := r.s.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	for _, j := range []*memJournal{log, {snap: r.j.snap, failAfter: -1}} {
		s, err := Open(j, Options{})
		if err != nil {
			t.Fatal(err)
		}
		kgs, err := s.ListKGs(r.ctx)
		if err != nil || len(kgs) != 1 {
			t.Fatalf("KGs %+v, %v", kgs, err)
		}
		evs, err := s.DefinitionEvents(r.ctx, kgs[0].ID)
		if err != nil || len(evs) != 0 {
			t.Errorf("an old journal has the record %+v, %v", evs, err)
		}
		if kgs[0].DefinitionSetHash != r.fx.Reg.Hash() {
			t.Errorf("an old journal gives the KG the set %s, wanted the one it was made with", kgs[0].DefinitionSetHash)
		}
	}
}

// A record or a part of a snapshot that moves the definitions out of turn, with a cause that is not one, or of a KG that
// is not there is refused.
// [REQ-788]
func TestRecordsOfDefinitionsThatMakeNoSenseAreRefused(t *testing.T) {
	good := newJRig(t, Options{}, 0)
	if _, err := good.s.AdoptDefinitions(good.ctx, mdMove(good.rig, 2)); err != nil {
		t.Fatal(err)
	}
	created := good.j.records[0]
	ev := graph.DefinitionEvent{Ordinal: 1, SetNo: 2, SetHash: mdSet(2), ModelHash: mdSet(0), FromSeq: 1, Generation: 1, Cause: graph.DefinitionsFollow}
	second, badCause := ev, ev
	second.Ordinal, badCause.Cause = 2, "other"
	id := good.kg.ID.String()
	for name, in := range map[string][][]byte{
		"a move that is not gob":        {created, {recordVersion, kindAdopt, 1, 2, 3}},
		"a move of a KG that is absent": {record(t, kindAdopt, wAdopt{KG: id, Event: ev})},
		"a move of a KG with a bad id":  {created, record(t, kindAdopt, wAdopt{KG: "bad id!", Event: ev})},
		"a move out of turn":            {created, record(t, kindAdopt, wAdopt{KG: id, Event: second})},
		"a move for no cause":           {created, record(t, kindAdopt, wAdopt{KG: id, Event: badCause})},
	} {
		if _, err := Open(&memJournal{records: in, failAfter: -1}, Options{}); err == nil {
			t.Errorf("%s: the store opened", name)
		}
	}
	for name, p := range map[string]snapPart{
		"a snapshot with a move out of turn":   {Kind: partDefs, Defs: []graph.DefinitionEvent{second}},
		"a snapshot with a move for no reason": {Kind: partDefs, Defs: []graph.DefinitionEvent{badCause}},
	} {
		if _, err := Open(&memJournal{snap: snapWithPart(t, p), failAfter: -1}, Options{}); err == nil {
			t.Errorf("%s: the store opened", name)
		}
	}
	if _, err := Open(&memJournal{snap: snapWithPart(t, snapPart{Kind: partDefs, Defs: []graph.DefinitionEvent{ev}}), failAfter: -1}, Options{}); err != nil {
		t.Errorf("a snapshot with a good record: %v", err)
	}
}

// A move needs the lease, a whole request and no apply half done, and a move to what the KG has writes nothing; a move
// that the journal cannot take is not applied.
// [REQ-788] [REQ-789]
func TestAMoveOfTheDefinitionsIsCheckedBeforeItIsWritten(t *testing.T) {
	r := newJRig(t, Options{}, 2)
	s := r.s
	made := mdMove(r.rig, 0)
	made.SetHash = r.fx.Reg.Hash()
	bad, lost := mdMove(r.rig, 1), mdMove(r.rig, 1)
	bad.Cause, lost.Lease.Attempt = "", lost.Lease.Attempt+1
	ghost, err := kernel.ParseID[graph.KGKind]("kg-md-not-there")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what string
		req  graph.AdoptRequest
		code kernel.Code
	}{
		{"an incomplete request", bad, kernel.CodeInvalidValue},
		{"a lease that is not the KG's", lost, graph.CodeLeaseLost},
		{"a KG that is not there", graph.AdoptRequest{KG: ghost, Lease: r.lease, SetHash: mdSet(1), ModelHash: mdSet(1), Cause: graph.DefinitionsFollow},
			graph.CodeKGNotFound},
	} {
		_, err := s.AdoptDefinitions(r.ctx, c.req)
		wantCode(t, c.what, err, c.code)
	}
	if _, err := s.DefinitionEvents(r.ctx, ghost); kernel.CodeOf(err) != graph.CodeKGNotFound {
		t.Errorf("the record of a KG that is not there: %v", err)
	}
	if _, err := s.AdoptDefinitions(r.ctx, made); err != nil {
		t.Fatal(err)
	}
	run, err := r.a.Begin(r.ctx, r.kg.ID, r.lease, r.fx.World(1, 2, 2))
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Next(r.ctx); err != nil {
		t.Fatal(err)
	}
	_, err = s.AdoptDefinitions(r.ctx, mdMove(r.rig, 1))
	wantCode(t, "a move while a chunked apply is half done", err, graph.CodeApplyInProgress)
	if err := r.a.Abandon(r.ctx, r.kg.ID, r.lease); err != nil {
		t.Fatal(err)
	}
	r.j.failAfter = r.j.appended
	_, err = s.AdoptDefinitions(r.ctx, mdMove(r.rig, 1))
	wantCode(t, "a move the journal cannot take", err, kernel.CodeInternal)
	if got := mdSeen(t, r.rig, s); got != fmt.Sprintf("%s []", r.fx.Reg.Hash()) {
		t.Errorf("refused moves left %s", got)
	}
}
