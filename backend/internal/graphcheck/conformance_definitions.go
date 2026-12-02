package graphcheck

import (
	"fmt"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The record of the definitions a KG writes with (ADR-0142 decisions 7, 11 and 13, ADR-0144): a move needs the lease, a
// lease needs the definitions the KG writes with, versions sealed after a move carry the new set, the record is not
// rewound and the same moves in the same order give the same versions.
func definitionCases() []Case {
	return []Case{
		{"versions_sealed_after_a_move_of_the_definitions_carry_the_new_set", caseDefsSeal},
		{"lease_is_refused_to_other_definitions_than_the_kg_writes_with", caseDefsLease},
		{"definitions_move_only_under_the_lease_and_with_a_whole_request", caseDefsNeedLease},
		{"moving_to_the_definitions_the_kg_has_writes_nothing", caseDefsSame},
		{"definition_record_is_not_rewound_by_a_restore", caseDefsRestore},
		{"same_moves_in_the_same_order_give_the_same_versions", caseDefsReplay},
	}
}

// defsOf is the record of definitions of the store: every adapter that runs the suite keeps one.
func defsOf(tb TB, s graph.Store) graph.DefinitionCatalog {
	tb.Helper()
	d, ok := s.(graph.DefinitionCatalog)
	if !ok {
		tb.Fatalf("the store %T does not keep the definitions its KGs write with (graph.DefinitionCatalog)", s)
	}
	return d
}

// defSetHash is a made-up effective hash of the definition set number no.
func defSetHash(no int64) kernel.Hash {
	return kernel.HashBytes(fmt.Appendf(nil, "definition set D-%d", no))
}

// defMove asks to move the KG of e to the set no, of the same model, under the lease of e at the time of its clock.
func defMove(e *env, no int64) graph.AdoptRequest {
	return graph.AdoptRequest{KG: e.kg.ID, Lease: e.lease, SetNo: no, SetHash: defSetHash(no), ModelHash: e.fx.Reg.Hash(),
		Cause: graph.DefinitionsFollow, Now: e.clock.Now()}
}

// defAdopt moves the KG of e to the set no and returns the KG the store gives back.
func defAdopt(e *env, no int64) graph.KG {
	e.tb.Helper()
	kg, err := defsOf(e.tb, e.store).AdoptDefinitions(e.ctx, defMove(e, no))
	fatalIf(e.tb, err, fmt.Sprintf("move to D-%d", no))
	return kg
}

// defEvents lists the record of the KG of e.
func defEvents(e *env) []graph.DefinitionEvent {
	e.tb.Helper()
	evs, err := defsOf(e.tb, e.store).DefinitionEvents(e.ctx, e.kg.ID)
	fatalIf(e.tb, err, "definition events")
	return evs
}

// defSame compares two rows of the record, the time as a time.
func defSame(a, b graph.DefinitionEvent) bool {
	at := a.At.Equal(b.At)
	a.At, b.At = time.Time{}, time.Time{}
	return at && a == b
}

// defCurrent checks the hash that GetKG and ListKGs give for the KG of e.
func defCurrent(e *env, want kernel.Hash, what string) {
	e.tb.Helper()
	kg, err := e.store.GetKG(e.ctx, e.kg.ID.String())
	fatalIf(e.tb, err, "get KG")
	check(e.tb, kg.DefinitionSetHash == want, "%s: GetKG gives the definition set %s, wanted %s", what, kg.DefinitionSetHash, want)
	all, err := e.store.ListKGs(e.ctx)
	fatalIf(e.tb, err, "list KGs")
	check(e.tb, len(all) == 1 && all[0].DefinitionSetHash == want, "%s: ListKGs gives %+v", what, all)
}

func defSeal(e *env, what string) graph.SealResult {
	e.tb.Helper()
	res, err := e.a.Seal(e.ctx, e.kg.ID, e.lease, graph.SealSync)
	fatalIf(e.tb, err, what)
	check(e.tb, res.Created, "%s made no version", what)
	return res
}

func caseDefsSeal(tb TB, f Factory) {
	e := newEnv(tb, f, graph.Options{})
	made := e.fx.Reg.Hash()
	e.apply(e.fx.World(1, 1, 1))
	one := defSeal(e, "seal 1")
	check(tb, one.Version.DefinitionSetHash == made, "version 1 carries %s, wanted the set the KG was made with", one.Version.DefinitionSetHash)
	before := e.head()
	kg := defAdopt(e, 3)
	check(tb, kg.DefinitionSetHash == defSetHash(3) && kg.Generation == 1, "the KG after the move: %+v", kg)
	defCurrent(e, defSetHash(3), "after the move")
	evs := defEvents(e)
	want := graph.DefinitionEvent{Ordinal: 1, SetNo: 3, SetHash: defSetHash(3), ModelHash: made, FromSeq: before.AppliedSeq + 1,
		Generation: 1, Cause: graph.DefinitionsFollow, At: epoch}
	check(tb, len(evs) == 1 && defSame(evs[0], want), "the record after the move: %+v, wanted %+v", evs, want)
	e.apply(graph.Batch{Objects: []graph.ObjectUpsert{e.fx.Site("S00", "Other Road")}})
	head := e.head()
	two := defSeal(e, "seal 2")
	id, err := graph.NewVersionID(one.Version.ID, defSetHash(3), head.InputDigest, 1)
	fatalIf(tb, err, "version id")
	old, err := graph.NewVersionID(one.Version.ID, made, head.InputDigest, 1)
	fatalIf(tb, err, "version id with the old set")
	check(tb, two.Version.DefinitionSetHash == defSetHash(3), "version 2 carries %s, wanted the new set", two.Version.DefinitionSetHash)
	check(tb, two.Version.ID == id && id != old, "version 2 is %s, wanted %s (with the old set it would be %s)", two.Version.ID, id, old)
	versions, err := e.store.Versions(e.ctx, e.kg.ID)
	fatalIf(tb, err, "versions")
	check(tb, len(versions) == 2, "%d versions", len(versions))
	check(tb, versions[0].DefinitionSetHash == made && versions[1].DefinitionSetHash == defSetHash(3), "stored versions %+v", versions)
}

func caseDefsLease(tb TB, f Factory) {
	e := newEnv(tb, f, graph.Options{})
	req := graph.LeaseRequest{KG: e.kg.ID, Owner: e.lease.Owner, Semantic: 1, TTL: 30 * time.Second, Now: e.clock.Now(), DefinitionSetHash: defSetHash(2)}
	_, err := e.store.AcquireLease(e.ctx, req)
	wantCode(tb, "a lease for a set the KG does not write with", err, graph.CodeLeaseDefinitionsDiffer)
	cur, held, err := e.store.Lease(e.ctx, e.kg.ID)
	fatalIf(tb, err, "lease")
	check(tb, held && cur.Attempt == e.lease.Attempt, "the refused request changed the lease: %+v", cur)
	req.DefinitionSetHash = e.fx.Reg.Hash()
	e.lease, err = e.store.AcquireLease(e.ctx, req)
	fatalIf(tb, err, "a lease for the set the KG was made with")
	defAdopt(e, 2)
	fatalIf(tb, e.a.Release(e.ctx, e.lease), "release")
	req.Owner = "defs-other"
	_, err = e.store.AcquireLease(e.ctx, req)
	wantCode(tb, "a lease for the set the KG wrote with before the move", err, graph.CodeLeaseDefinitionsDiffer)
	_, held, err = e.store.Lease(e.ctx, e.kg.ID)
	fatalIf(tb, err, "lease")
	check(tb, !held, "a refused request took the lease")
	req.DefinitionSetHash = defSetHash(2)
	taken, err := e.store.AcquireLease(e.ctx, req)
	fatalIf(tb, err, "a lease for the set the KG writes with")
	check(tb, taken.Owner == "defs-other", "the lease went to %s", taken.Owner)
	fatalIf(tb, e.store.ReleaseLease(e.ctx, taken), "release")
	req.DefinitionSetHash = kernel.Hash{}
	_, err = e.store.AcquireLease(e.ctx, req)
	fatalIf(tb, err, "a lease request without a set is not checked")
}

func caseDefsNeedLease(tb TB, f Factory) {
	e := newEnv(tb, f, graph.Options{ChunkRows: 3})
	defs := defsOf(tb, e.store)
	stranger := defMove(e, 2)
	stranger.Lease.Owner = "someone-else"
	_, err := defs.AdoptDefinitions(e.ctx, stranger)
	wantCode(tb, "a move by another owner", err, graph.CodeLeaseLost)
	bad := []graph.AdoptRequest{defMove(e, 2), defMove(e, -1), defMove(e, 2), defMove(e, 2), defMove(e, 2)}
	bad[0].Cause, bad[2].SetHash, bad[3].ModelHash, bad[4].KG = "other", kernel.Hash{}, kernel.Hash{}, graph.KGID{}
	for i, r := range bad {
		_, err = defs.AdoptDefinitions(e.ctx, r)
		wantCode(tb, fmt.Sprintf("an incomplete request %d", i), err, kernel.CodeInvalidValue)
	}
	run := e.begin(e.fx.World(1, 2, 2))
	e.step(run)
	_, err = defs.AdoptDefinitions(e.ctx, defMove(e, 2))
	wantCode(tb, "a move while a chunked apply is half done", err, graph.CodeApplyInProgress)
	for !run.Done() {
		e.step(run)
	}
	fatalIf(tb, e.a.Release(e.ctx, e.lease), "release")
	_, err = defs.AdoptDefinitions(e.ctx, defMove(e, 2))
	wantCode(tb, "a move with a released lease", err, graph.CodeLeaseLost)
	lease, err := e.a.Acquire(e.ctx, e.kg.ID)
	fatalIf(tb, err, "acquire")
	_, err = e.clock.Advance(31 * time.Second)
	fatalIf(tb, err, "advance")
	e.lease = lease
	_, err = defs.AdoptDefinitions(e.ctx, defMove(e, 2))
	wantCode(tb, "a move with a lease that ran out", err, graph.CodeLeaseLost)
	check(tb, len(defEvents(e)) == 0, "a refused move left a row")
	defCurrent(e, e.fx.Reg.Hash(), "after the refused moves")
	_, err = defs.AdoptDefinitions(e.ctx, graph.AdoptRequest{KG: kernelID(tb), Lease: lease, SetNo: 2, SetHash: defSetHash(2),
		ModelHash: e.fx.Reg.Hash(), Cause: graph.DefinitionsFollow, Now: e.clock.Now()})
	wantCode(tb, "a move of a KG that is not there", err, graph.CodeKGNotFound)
	_, err = defs.DefinitionEvents(e.ctx, kernelID(tb))
	wantCode(tb, "the record of a KG that is not there", err, graph.CodeKGNotFound)
}

func caseDefsSame(tb TB, f Factory) {
	e := newEnv(tb, f, graph.Options{})
	defs := defsOf(tb, e.store)
	made := graph.AdoptRequest{KG: e.kg.ID, Lease: e.lease, SetNo: 0, SetHash: e.fx.Reg.Hash(), ModelHash: e.fx.Reg.Hash(),
		Cause: graph.DefinitionsFollow, Now: e.clock.Now()}
	_, err := defs.AdoptDefinitions(e.ctx, made)
	fatalIf(tb, err, "a move to what the KG was made with")
	check(tb, len(defEvents(e)) == 0, "a move to what the KG was made with wrote a row")
	defAdopt(e, 4)
	e.apply(e.fx.World(1, 1, 1))
	defAdopt(e, 4)
	accept := defMove(e, 4)
	accept.Cause = graph.DefinitionsAccept
	_, err = defs.AdoptDefinitions(e.ctx, accept)
	fatalIf(tb, err, "the same set for another cause")
	evs := defEvents(e)
	check(tb, len(evs) == 1 && evs[0].FromSeq == 1 && evs[0].SetNo == 4, "moves to the same set wrote rows: %+v", evs)
	other := defMove(e, 4)
	other.ModelHash = defSetHash(40)
	_, err = defs.AdoptDefinitions(e.ctx, other)
	fatalIf(tb, err, "the same set with another model")
	again := defMove(e, 5)
	again.SetHash = defSetHash(4)
	_, err = defs.AdoptDefinitions(e.ctx, again)
	fatalIf(tb, err, "another number with the same hash")
	evs = defEvents(e)
	check(tb, len(evs) == 3 && evs[1].Ordinal == 2 && evs[2].Ordinal == 3 && evs[2].FromSeq == 2, "the record %+v", evs)
	defCurrent(e, defSetHash(4), "after the moves")
}

func caseDefsRestore(tb TB, f Factory) {
	e := newEnv(tb, f, graph.Options{ChunkRows: 3})
	e.apply(e.fx.World(1, 1, 1))
	defSeal(e, "seal 1")
	first := e.head().AppliedSeq
	e.apply(graph.Batch{Objects: []graph.ObjectUpsert{e.fx.Site("S00", "Other Road")}})
	defAdopt(e, 2)
	run := e.begin(e.fx.World(1, 2, 2))
	e.step(run)
	fatalIf(tb, e.a.Abandon(e.ctx, e.kg.ID, e.lease), "abandon")
	evs := defEvents(e)
	check(tb, len(evs) == 1 && evs[0].FromSeq == first+2 && evs[0].Generation == 1, "the record after the abandon: %+v", evs)
	e.apply(graph.Batch{Objects: []graph.ObjectUpsert{e.fx.Site("S00", "Third Road")}})
	kg, err := e.a.Restore(e.ctx, e.kg.ID, first)
	fatalIf(tb, err, "restore")
	check(tb, kg.Generation == 2 && kg.DefinitionSetHash == defSetHash(2), "the KG after the restore: %+v", kg)
	defCurrent(e, defSetHash(2), "after the restore")
	after := defEvents(e)
	check(tb, len(after) == 1 && defSame(after[0], evs[0]), "the restore changed the record: %+v", after)
	e.apply(graph.Batch{Objects: []graph.ObjectUpsert{e.fx.Site("S00", "Fourth Road")}})
	sealed := defSeal(e, "seal after the restore")
	check(tb, sealed.Version.DefinitionSetHash == defSetHash(2) && sealed.Version.Generation == 2, "version after the restore %+v", sealed.Version)
	defAdopt(e, 3)
	after = defEvents(e)
	check(tb, len(after) == 2 && after[1].Generation == 2 && after[1].FromSeq == first+2, "a move after the restore: %+v", after)
}

// defPlay applies, seals and moves the definitions in one fixed order and returns the versions and the record.
func defPlay(e *env) ([]graph.Version, []graph.DefinitionEvent) {
	e.tb.Helper()
	e.apply(e.fx.World(1, 2, 2))
	defSeal(e, "seal 1")
	defAdopt(e, 2)
	e.apply(graph.Batch{Objects: []graph.ObjectUpsert{e.fx.Site("S00", "Other Road")}})
	defSeal(e, "seal 2")
	_, err := e.clock.Advance(time.Second)
	fatalIf(e.tb, err, "advance")
	defAdopt(e, 3)
	e.apply(graph.Batch{Objects: []graph.ObjectUpsert{e.fx.Site("S00", "Third Road")}})
	defSeal(e, "seal 3")
	versions, err := e.store.Versions(e.ctx, e.kg.ID)
	fatalIf(e.tb, err, "versions")
	return versions, defEvents(e)
}

func caseDefsReplay(tb TB, f Factory) {
	// the change numbers depend on how an apply is cut into chunks, so both runs cut alike
	v1, d1 := defPlay(newEnv(tb, f, graph.Options{ChunkRows: 3}))
	v2, d2 := defPlay(newEnv(tb, f, graph.Options{ChunkRows: 3}))
	check(tb, len(v1) == 3 && len(v2) == 3 && len(d1) == 2 && len(d2) == 2, "versions %d and %d, rows %d and %d", len(v1), len(v2), len(d1), len(d2))
	for i := range min(len(v1), len(v2)) {
		check(tb, v1[i].ID == v2[i].ID && v1[i].DefinitionSetHash == v2[i].DefinitionSetHash, "version %d differs: %s and %s", i+1, v1[i].ID, v2[i].ID)
	}
	for i := range min(len(d1), len(d2)) {
		check(tb, defSame(d1[i], d2[i]), "row %d of the record differs: %+v and %+v", i+1, d1[i], d2[i])
	}
	if len(v1) == 3 {
		check(tb, v1[0].DefinitionSetHash != v1[1].DefinitionSetHash && v1[1].DefinitionSetHash != v1[2].DefinitionSetHash, "the versions do not follow the moves: %+v", v1)
	}
}
