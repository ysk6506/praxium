package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The tests of the order of two builds by the standard model a row was written with, and of the acceptance (ADR-0164). Their names
// start with dgr so that they never meet a name of the other tests of this unit; they declare no method. A build other than this one is
// a model whose Standard is another hash: its standard model is the one of a newer release that this build does not know.

// dgrRelabelled is the standard model of a newer release that changed its labels and its model version only: another hash, the same
// shape.
func dgrRelabelled(t *testing.T, base *model.Registry) *model.Registry {
	t.Helper()
	defs := base.Definitions()
	defs.ModelVersion++
	defs.ObjectTypes[0].Description = "relabelled by a newer release"
	reg, err := model.NewRegistry(defs)
	noErr(t, "the relabelled standard model", err)
	if reg.Hash() == base.Hash() {
		t.Fatal("the relabelled model has the hash of the standard model")
	}
	return reg
}

// dgrNewer is m as a newer build holds it: its standard model is std, a hash this build knows no release of.
func dgrNewer(m SchemaModel, std string) SchemaModel {
	m.DefinitionSetNo, m.DefinitionSet, m.Standard = 0, kernel.Hash{}, kernel.HashBytes([]byte(std))
	return m
}

// dgrStandards are the standard models the rows of the record of the KG say, in order ("-" for a row that says none).
func dgrStandards(t *testing.T, r *oiaRig) string {
	t.Helper()
	return sxText(t, r.admin, `SELECT COALESCE(string_agg(COALESCE(encode(standard_hash, 'hex'), '-') || ':' || cause, ',' ORDER BY ordinal), '')
		FROM kg_definition_event WHERE kg_id = $1`, r.kg.String())
}

// dgrSealed seals the KG under a lease of the writer and gives the id of the version.
func dgrSealed(t *testing.T, w pxtWriter, kg graph.KGID) string {
	t.Helper()
	ctx := context.Background()
	lease, err := w.app.Acquire(ctx, kg)
	noErr(t, "lease", err)
	defer func() { noErr(t, "release", w.app.Release(ctx, lease)) }()
	res, err := w.app.Seal(ctx, kg, lease, graph.SealSync)
	noErr(t, "seal", err)
	return res.Version.ID.String()
}

// dgrAccepted takes the KG back to the writer's definitions under a lease of the writer.
func dgrAccepted(t *testing.T, w pxtWriter, kg graph.KGID) (Acceptance, error) {
	t.Helper()
	ctx := context.Background()
	lease, err := w.app.Acquire(ctx, kg)
	noErr(t, "lease", err)
	defer func() { noErr(t, "release", w.app.Release(ctx, lease)) }()
	return w.st.AcceptDefinitions(ctx, kg, lease, oiaAt)
}

// [REQ-792] [REQ-813]
// The order of a server against what a KG writes with, with the same set: the standard model a row says decides when it is not the
// server's own (a release before the server is behind it; one the server does not know is ahead of it); a row that says none, a row of the
// server's own standard model and a KG without a row made from a hash that is no standard model are judged by the shape as before; the
// number of the set comes first.
func TestDgrTheStandardModelOfTheRowTellsTheOrderOfTwoBuildsWithOneSet(t *testing.T) {
	std := sxStandard(t, true)
	own := std.standard()
	if !releasedStandards()[own] {
		t.Fatal("this build does not hold the record of its own standard model")
	}
	newer := dgrNewer(std, "dgr newer")
	newer.Registry = dgrRelabelled(t, std.Registry)
	shape := oiaManifestOf(t, std)
	rel, err := pgschema.Relate(shape, oiaManifestOf(t, newer))
	noErr(t, "relate", err)
	row := func(no int64, m kernel.Hash, s kernel.Hash) writing {
		return writing{DefinitionEvent: graph.DefinitionEvent{Ordinal: 1, SetNo: no, ModelHash: m}, standard: s, recorded: s != (kernel.Hash{})}
	}
	stdHash, newHash := std.Registry.Hash(), newer.Registry.Hash()
	for _, c := range []struct {
		name   string
		w      writing
		server SchemaModel
		shape  string
		want   order
	}{
		{"a row of a release before the newer build", row(0, stdHash, own), newer, stdHash.String(), orderAhead},
		{"the same row by the shape alone (before ADR-0164)", row(0, stdHash, kernel.Hash{}), newer, stdHash.String(), orderBehind},
		{"a KG without a row made from the standard model of a release", legacyWriting(graph.DefinitionEvent{SetHash: stdHash, ModelHash: stdHash}),
			newer, stdHash.String(), orderAhead},
		{"a row of the newer build, to this one", row(0, newHash, newer.Standard), std, newHash.String(), orderBehind},
		{"a row of a build this one does not know, though the shape says ahead", row(0, newHash, kernel.HashBytes([]byte("dgr other"))), std,
			stdHash.String(), orderBehind},
		{"a row of the server's own standard model", row(0, newHash, own), std, stdHash.String(), orderAhead},
		{"a KG without a row made from no standard model", legacyWriting(graph.DefinitionEvent{SetHash: newHash, ModelHash: newHash}), std,
			stdHash.String(), orderAhead},
		{"a newer set comes first", row(1, newHash, own), dgrNewer(std, "dgr other"), stdHash.String(), orderBehind},
		{"the same model", row(0, newHash, kernel.HashBytes([]byte("dgr other"))), newer, stdHash.String(), orderSame},
	} {
		if got := orderBy(c.w, c.server, rel, c.shape); got != c.want {
			t.Errorf("%s: the order %d, want %d", c.name, got, c.want)
		}
	}
}

// [REQ-792] [REQ-813]
// A newer build whose standard model changed its labels only (another hash, the same shape) follows a KG that this build made and wrote:
// its start adds its model to the record, the KG moves to its definitions and it writes; the row says its standard model. This build then
// reads the KG and is refused its writes (server_behind), and does not add its model to the shape. A server of a build this one does not
// know either, whose model has more than the shape, is behind the newer build's row too, and the acceptance refuses it, since the shape
// has no place for its model.
func TestDgrANewerBuildWithARelabelledStandardModelWritesAndThisBuildIsBehindIt(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	newer := dgrNewer(r.std, "dgr relabelled")
	newer.Registry = dgrRelabelled(t, r.std.Registry)
	nw := pxtWriterOf(t, r.dsn, oiaFixed(newer), newer.Registry, 3)
	done, err := nw.st.AdjustOldSchemas(ctx)
	if err != nil || len(done) != 1 || !done[0].Adjusted {
		t.Fatalf("the start of the newer build: %+v %v", done, err)
	}
	oiaReason(t, "a write before the move", nw.st.WriteRefusal(ctx, r.kg), ReasonFollowPending)
	noErr(t, "the move", oiaAdopt(t, nw, r.kg, newer))
	noErr(t, "a write of the newer build", nw.pxtWrite(t, r.kg, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000001", "M7")}}))
	if got := dgrStandards(t, r); got != newer.Standard.String()+":follow" {
		t.Fatalf("the record says %s", got)
	}

	this := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 4)
	_, err = this.st.Snapshot(ctx, graph.ReadPoint{KG: r.kg, Kind: graph.ReadLatest})
	noErr(t, "a read of this build", err)
	oiaReason(t, "a write of this build", this.pxtWrite(t, r.kg, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000002", "M8")}}),
		ReasonServerBehind)
	_, err = this.st.ExtendStorageSchema(ctx, r.kg, r.std)
	oiaReason(t, "the physical addition of this build", err, ReasonServerBehind)

	more := r.org
	more.DefinitionSetNo = 0
	other := pxtWriterOf(t, r.dsn, oiaFixed(more), more.Registry, 5)
	oiaReason(t, "a server with more than the shape", other.st.WriteRefusal(ctx, r.kg), ReasonServerBehind)
	_, err = other.st.PreviewAccept(ctx, r.kg)
	oiaReason(t, "an acceptance the shape has no place for", err, ReasonNotAdditive)
	if _, err := dgrAccepted(t, other, r.kg); MismatchReason(err) != ReasonNotAdditive {
		t.Fatalf("the acceptance the shape has no place for: %v", err)
	}
	if got := dgrStandards(t, r); got != newer.Standard.String()+":follow" {
		t.Fatalf("a refused acceptance wrote: %s", got)
	}
}

// dgrUpDownUp is a KG of this build taken up to a newer build (whose standard model has an attribute more), back to this build by an
// acceptance, and up again, with a version sealed after each, on a database of its own. It gives the ids of the versions, and the
// standard models and the causes of the rows of the record.
func dgrUpDownUp(t *testing.T) (versions []string, record string) {
	t.Helper()
	r := oiaRigOf(t)
	ctx := context.Background()
	newer := dgrNewer(r.org, "dgr newer with an attribute more")
	nw := pxtWriterOf(t, r.dsn, oiaFixed(newer), newer.Registry, 3)
	this := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 4)
	versions = append(versions, dgrSealed(t, this, r.kg))

	_, err := nw.st.ExtendStorageSchema(ctx, r.kg, newer)
	noErr(t, "the physical addition of the newer build", err)
	noErr(t, "the move up", oiaAdopt(t, nw, r.kg, newer))
	noErr(t, "a write of the newer build", nw.pxtWrite(t, r.kg, r.oiaWithOrg("SN-000000")))
	versions = append(versions, dgrSealed(t, nw, r.kg))

	got, err := this.st.PreviewAccept(ctx, r.kg)
	noErr(t, "the preview", err)
	if !got.Behind || len(got.Leaving) != 1 || got.Leaving[0].Objects != 1 || got.Leaving[0].Estimated || got.Leaving[0].Attrs[0] != pxtOrgDoc ||
		got.From.Standard != newer.Standard || got.To.Standard != r.std.standard() || got.To.ModelHash != r.std.Registry.Hash() {
		t.Fatalf("the preview: %+v", got)
	}
	if rows := dgrStandards(t, r); strings.Count(rows, ":") != 1 {
		t.Fatalf("the preview wrote: %s", rows)
	}
	done, err := dgrAccepted(t, this, r.kg)
	if err != nil || !done.Accepted || done.FromSeq < 2 {
		t.Fatalf("the acceptance: %+v %v", done, err)
	}
	noErr(t, "a write of this build after the acceptance", this.pxtWrite(t, r.kg, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000001", "M9")}}))
	versions = append(versions, dgrSealed(t, this, r.kg))
	if again, err := dgrAccepted(t, this, r.kg); err != nil || again.Accepted || again.Behind {
		t.Fatalf("an acceptance with nothing to do: %+v %v", again, err)
	}

	up := pxtWriterOf(t, r.dsn, oiaFixed(newer), newer.Registry, 6) // the newer build started again
	oiaReason(t, "the newer build before it moves the KG again", up.st.WriteRefusal(ctx, r.kg), ReasonFollowPending)
	noErr(t, "the move up again", oiaAdopt(t, up, r.kg, newer))
	noErr(t, "a write of the newer build again", up.pxtWrite(t, r.kg, r.oiaWithOrg("SN-000002")))
	versions = append(versions, dgrSealed(t, up, r.kg))
	if ahead, err := up.st.PreviewAccept(ctx, r.kg); err != nil || ahead.Behind || len(ahead.Leaving) != 0 {
		t.Fatalf("the preview of a server that is not behind: %+v %v", ahead, err)
	}
	return versions, dgrStandards(t, r)
}

// [REQ-813]
// A KG goes up to a newer build, back by an acceptance and up again: the preview says what would leave the rows of now and writes
// nothing; the acceptance writes one row (the cause accept, this build's standard model) and this build writes; an acceptance with
// nothing to do writes nothing; the newer build then moves the KG forward by itself, a row more. Done twice, on two databases, the
// versions have the same ids and the records the same rows.
func TestDgrUpBackByAnAcceptanceAndUpAgainGivesTheSameVersionsTwice(t *testing.T) {
	first, record := dgrUpDownUp(t)
	newer := kernel.HashBytes([]byte("dgr newer with an attribute more")).String()
	own := sxStandard(t, true).standard().String()
	if want := newer + ":follow," + own + ":accept," + newer + ":follow"; record != want {
		t.Fatalf("the record:\n%s\nwant\n%s", record, want)
	}
	second, again := dgrUpDownUp(t)
	if strings.Join(first, ",") != strings.Join(second, ",") || record != again || len(first) != 4 {
		t.Fatalf("two runs differ:\n%v\n%v\n%s\n%s", first, second, record, again)
	}
}

// [REQ-813]
// An acceptance that cannot take the KG back is refused with its reason and writes nothing: a shape made by a newer generator
// (generator_ahead, and the message says the backup), a lease the caller does not hold.
func TestDgrAnAcceptanceIsRefusedForANewerGeneratorAndWithoutTheLease(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	newer := dgrNewer(r.org, "dgr newer")
	nw := pxtWriterOf(t, r.dsn, oiaFixed(newer), newer.Registry, 3)
	_, err := nw.st.ExtendStorageSchema(ctx, r.kg, newer)
	noErr(t, "the physical addition of the newer build", err)
	noErr(t, "the move up", oiaAdopt(t, nw, r.kg, newer))
	this := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 4)

	lease, err := nw.app.Acquire(ctx, r.kg)
	noErr(t, "the newer build holds the lease", err)
	if _, err := this.st.AcceptDefinitions(ctx, r.kg, graph.Lease{KG: r.kg, Owner: "dgr-not-the-holder", Attempt: 1}, oiaAt); kernel.CodeOf(err) != graph.CodeLeaseLost {
		t.Fatalf("an acceptance without the lease: %v", err)
	}
	noErr(t, "release", nw.app.Release(ctx, lease))
	if rows := dgrStandards(t, r); strings.Count(rows, ":") != 1 {
		t.Fatalf("a refused acceptance wrote: %s", rows)
	}

	sxRun(t, r.admin, `UPDATE kg_schema_state SET generator_version = generator_version + 1 WHERE kg_id = $1`, r.kg.String())
	_, err = this.st.PreviewAccept(ctx, r.kg)
	oiaReason(t, "the preview of a shape of a newer generator", err, ReasonGeneratorAhead)
	if !strings.Contains(err.Error(), "backup") {
		t.Fatalf("the refusal does not say the backup: %v", err)
	}
	if _, err := this.st.PreviewAccept(ctx, sxKG(t, 0xd99)); kernel.CodeOf(err) != graph.CodeKGNotFound {
		t.Fatalf("a KG that is not there: %v", err)
	}
}

// [REQ-813]
// An acceptance that stops after its row, before the query schemas are made from the server's model (a server that dies there), leaves the
// row; the next start of a server of this build makes them (the physical addition of its own model at the start, AdjustOldSchemas), and
// its writes go on.
func TestDgrAnAcceptanceStoppedBeforeItsQuerySchemasIsMendedByTheNextStart(t *testing.T) {
	pxtParallel(t)
	ctx := context.Background()
	dsn := NewTestDatabase(t)
	std := sxStandard(t, true)
	newer := dgrNewer(pxtOrgModelOn(t, std), "dgr newer with its query schema")
	maker := pxtWriterOf(t, dsn, oiaFixed(std), std.Registry, 1)
	fx, err := graph.NewFixture()
	noErr(t, "fixture", err)
	kg, err := maker.st.CreateKG(ctx, graph.KG{ID: sxKG(t, 0xd01), Name: "dgr", Role: graph.RoleTest, DefinitionSetHash: std.Registry.Hash(), CreatedAt: oiaAt})
	noErr(t, "make the KG", err)
	noErr(t, "the first load", maker.pxtWrite(t, kg.ID, fx.World(1, 1, 3)))
	nw := pxtWriterOf(t, dsn, oiaFixed(newer), newer.Registry, 3)
	_, err = nw.st.ExtendStorageSchema(ctx, kg.ID, newer)
	noErr(t, "the physical addition of the newer build", err)
	noErr(t, "the move up", oiaAdopt(t, nw, kg.ID, newer))

	this := pxtWriterOf(t, dsn, oiaFixed(std), std.Registry, 4)
	pxtWatch(this.st, &pxtSteps{stopAt: 1})
	if _, err := dgrAccepted(t, this, kg.ID); !errors.Is(err, errPxtStop) {
		t.Fatalf("the acceptance that stops at its first query schema: %v", err)
	}
	admin, err := sql.Open("postgres", dsn)
	noErr(t, "admin", err)
	t.Cleanup(func() { _ = admin.Close() })
	if got := sxText(t, admin, `SELECT string_agg(cause, ',' ORDER BY ordinal) FROM kg_definition_event WHERE kg_id = $1`, kg.ID.String()); got != "follow,accept" {
		t.Fatalf("the record after the stop: %s", got)
	}
	marks := func() string { s := pxtShape(t, admin, kg.ID, std); return s[strings.LastIndex(s, "|")+1:] }
	if !strings.Contains(marks(), "false") {
		t.Fatalf("every query schema has the mark of the server's model after the stop: %s", marks())
	}
	restarted := pxtWriterOf(t, dsn, oiaFixed(std), std.Registry, 5)
	done, err := restarted.st.AdjustOldSchemas(ctx)
	if err != nil || len(done) != 1 || !done[0].Adjusted {
		t.Fatalf("the next start: %+v %v", done, err)
	}
	if m := marks(); strings.Contains(m, "false") || m == "" {
		t.Fatalf("the query schemas after the next start: %s", m)
	}
	noErr(t, "a write after the next start", restarted.pxtWrite(t, kg.ID, graph.Batch{Objects: []graph.ObjectUpsert{fx.Server("SN-000001", "M9")}}))
}

// [REQ-813] [REQ-244]
// The count of a preview: one statement for each type, over the keys of the documents and the columns of the table of volatile values;
// every object of a type the server's model has not; a table of more rows than the limit counted on a sample of its pages, said as an
// estimate. What leaves is what the shape has and the plan has not, type by type.
func TestDgrThePreviewCountsTheObjectsWithALeavingValueAndSamplesALargeTable(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	// A preview stores nothing (REQ-244): the record of the KG and the events of its definitions are what they were after the counts.
	kept := func() string {
		return sxText(t, r.admin, `SELECT md5(COALESCE((SELECT string_agg(e::text, ',' ORDER BY ordinal) FROM kg_definition_event e WHERE kg_id = $1), '') ||
			(SELECT c::text FROM kg_catalog c WHERE kg_id = $1))`, r.kg.String())
	}
	before := kept()
	defer func() {
		if after := kept(); after != before {
			t.Errorf("the preview wrote: %s then %s", before, after)
		}
	}()
	st := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 4).st
	a, err := st.access(ctx, r.kg)
	noErr(t, "access", err)
	server, ok := r.std.Registry.ObjectTypeByName("PhysicalServer")
	if !ok {
		t.Fatal("no PhysicalServer")
	}
	both := Leaving{TypeNo: server.TypeNo, docs: []int{graph.AttrServerModel}, state: []int{32, 203}}
	noErr(t, "the count of a document and of volatile values", st.countLeaving(ctx, a, &both, AcceptCountLimit))
	whole := Leaving{TypeNo: server.TypeNo, Whole: true}
	noErr(t, "the count of a whole type", st.countLeaving(ctx, a, &whole, AcceptCountLimit))
	none := Leaving{TypeNo: server.TypeNo, state: []int{32}}
	noErr(t, "the count of volatile values alone", st.countLeaving(ctx, a, &none, AcceptCountLimit))
	if both.Objects != 3 || whole.Objects != 3 || none.Objects != 0 || both.Estimated || whole.Estimated {
		t.Fatalf("the counts: %+v %+v %+v", both, whole, none)
	}
	sxRun(t, r.admin, `ANALYZE `+pgschema.Qualified(pgschema.SchemaName(1), pgschema.TypeTable(server.TypeNo)))
	sampled := Leaving{TypeNo: server.TypeNo, Whole: true}
	noErr(t, "the count on a sample", st.countLeaving(ctx, a, &sampled, 1))
	if !sampled.Estimated || sampled.Objects%3 != 0 {
		t.Fatalf("the count on a sample: %+v", sampled)
	}

	shape := oiaManifestOf(t, r.org)
	plan := shape
	plan.Types = nil
	for _, ty := range shape.Types {
		switch ty.TypeNo {
		case server.TypeNo:
			ty.Docs = ty.Docs[:len(ty.Docs)-1]
			ty.State = nil
		case shape.Types[0].TypeNo:
			continue
		}
		plan.Types = append(plan.Types, ty)
	}
	got := leavingOf(shape, plan)
	if len(got) != 2 || !got[0].Whole || got[0].TypeNo != shape.Types[0].TypeNo || got[1].TypeNo != server.TypeNo || got[1].Whole ||
		len(got[1].docs) != 1 || got[1].docs[0] != pxtOrgDoc || len(got[1].state) != 2 || got[1].Attrs[len(got[1].Attrs)-1] != pxtOrgDoc {
		t.Fatalf("what leaves: %+v", got)
	}
}

// [REQ-813] [REQ-815]
// A server of the same model whose set is older than the one the KG writes with (a folder of definitions from before) is behind it as
// its lease is: the acceptance takes the KG back to the server's set, with nothing that leaves. A lease of an engine older than the applied
// one and a KG that is not there are refused. The KGs an older generator made are listed for the start to say so before it brings them up.
func TestDgrAnOlderSetOfTheSameModelIsTakenBackAndTheStartListsTheOlderGenerators(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	later := r.std
	later.DefinitionSetNo, later.DefinitionSet = 5, kernel.HashBytes([]byte("dgr D-5"))
	lw := pxtWriterOf(t, r.dsn, oiaFixed(later), later.Registry, 3)
	noErr(t, "the move to D-5", oiaAdopt(t, lw, r.kg, later))
	this := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 4)
	seen, err := this.st.PreviewAccept(ctx, r.kg)
	if err != nil || !seen.Behind || len(seen.Leaving) != 0 || seen.From.SetNo != 5 || seen.To.SetNo != 0 {
		t.Fatalf("the preview of an older set of the same model: %+v %v", seen, err)
	}
	lease, err := this.app.Acquire(ctx, r.kg)
	noErr(t, "lease", err)
	old := lease
	old.Semantic = 0
	if _, err := this.st.AcceptDefinitions(ctx, r.kg, old, oiaAt); kernel.CodeOf(err) != graph.CodeSemanticTooLow {
		t.Fatalf("an acceptance of an older engine: %v", err)
	}
	done, err := this.st.AcceptDefinitions(ctx, r.kg, lease, oiaAt)
	noErr(t, "release", this.app.Release(ctx, lease))
	if err != nil || !done.Accepted || len(done.Leaving) != 0 {
		t.Fatalf("the acceptance of an older set: %+v %v", done, err)
	}
	if _, err := this.st.AcceptDefinitions(ctx, sxKG(t, 0xd98), lease, oiaAt); kernel.CodeOf(err) != graph.CodeKGNotFound {
		t.Fatalf("a KG that is not there: %v", err)
	}

	if raises, err := this.st.GeneratorsBehind(ctx); err != nil || len(raises) != 0 {
		t.Fatalf("a KG of this generator is listed: %+v %v", raises, err)
	}
	sxRun(t, r.admin, `UPDATE kg_schema_state SET generator_version = generator_version - 1 WHERE kg_id = $1`, r.kg.String())
	raises, err := this.st.GeneratorsBehind(ctx)
	if err != nil || len(raises) != 1 || raises[0].KG != r.kg || raises[0].From != pgschema.GeneratorVersion-1 || raises[0].To != pgschema.GeneratorVersion {
		t.Fatalf("the KGs of an older generator: %+v %v", raises, err)
	}
}

// [REQ-813]
// An acceptance waits for the state of the KG: a half-done apply and a restore refuse it (and a move of the definitions too) and write
// nothing. A model that conflicts with the shape, a model without a registry, a table that is not there and a column that is not are
// refused as errors and not counted. A write of a server whose kept access is older than the record of the definitions plans again.
func TestDgrAnAcceptanceWaitsForTheStateOfTheKGAndRefusesWhatItCannotJudge(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	this := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 4)
	noErr(t, "a write that keeps the access", this.pxtWrite(t, r.kg, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000003", "M3")}}))
	later := r.std
	later.DefinitionSetNo, later.DefinitionSet = 5, kernel.HashBytes([]byte("dgr D-5"))
	lw := pxtWriterOf(t, r.dsn, oiaFixed(later), later.Registry, 3)
	noErr(t, "the move to D-5", oiaAdopt(t, lw, r.kg, later))
	if err := this.pxtWrite(t, r.kg, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000004", "M4")}}); err != nil && kernel.CodeOf(err) != graph.CodeHeadMoved {
		t.Fatalf("a write on an access older than the record: %v", err)
	}

	lease, err := this.app.Acquire(ctx, r.kg)
	noErr(t, "lease", err)
	head := pgschema.Qualified(pgschema.SchemaName(1), pgschema.TableHead)
	before := dgrStandards(t, r)
	sxRun(t, r.admin, `UPDATE `+head+` SET apply_id = 'dgr-half-done' WHERE id = 1`)
	if _, err := this.st.AcceptDefinitions(ctx, r.kg, lease, oiaAt); kernel.CodeOf(err) != graph.CodeApplyInProgress {
		t.Fatalf("an acceptance while an apply is half done: %v", err)
	}
	sxRun(t, r.admin, `UPDATE `+head+` SET apply_id = '', work = 'restoring', work_floor = 1 WHERE id = 1`)
	if _, err := this.st.AcceptDefinitions(ctx, r.kg, lease, oiaAt); kernel.CodeOf(err) != CodeKGRestoring {
		t.Fatalf("an acceptance while the KG is restored: %v", err)
	}
	if _, err := this.st.AdoptDefinitions(ctx, graph.AdoptRequest{KG: r.kg, Lease: lease, SetNo: 6, SetHash: kernel.HashBytes([]byte("dgr D-6")),
		ModelHash: r.std.Registry.Hash(), Cause: graph.DefinitionsFollow, Now: oiaAt}); kernel.CodeOf(err) != CodeKGRestoring {
		t.Fatalf("a move while the KG is restored: %v", err)
	}
	sxRun(t, r.admin, `UPDATE `+head+` SET work = '' WHERE id = 1`)
	old := lease
	old.Semantic = 0
	if _, err := this.st.AdoptDefinitions(ctx, graph.AdoptRequest{KG: r.kg, Lease: old, SetNo: 6, SetHash: kernel.HashBytes([]byte("dgr D-6")),
		ModelHash: r.std.Registry.Hash(), Cause: graph.DefinitionsFollow, Now: oiaAt}); kernel.CodeOf(err) != graph.CodeSemanticTooLow {
		t.Fatalf("a move of an older engine: %v", err)
	}
	noErr(t, "release", this.app.Release(ctx, lease))
	if after := dgrStandards(t, r); after != before {
		t.Fatalf("a refused acceptance or move wrote: %s, was %s", after, before)
	}

	clash := pxtWriterOf(t, r.dsn, oiaFixed(oiaRetypedModel(t, r.std)), r.std.Registry, 5)
	_, err = clash.st.PreviewAccept(ctx, r.kg)
	oiaReason(t, "the preview of a model that conflicts with the shape", err, ReasonNotAdditive)
	none := pxtWriterOf(t, r.dsn, oiaFixed(SchemaModel{}), r.std.Registry, 6)
	if _, err := none.st.PreviewAccept(ctx, r.kg); err == nil {
		t.Fatal("the preview of a model without a registry")
	}
	a, err := this.st.access(ctx, r.kg)
	noErr(t, "access", err)
	server, ok := r.std.Registry.ObjectTypeByName("PhysicalServer")
	if !ok {
		t.Fatal("no PhysicalServer")
	}
	if err := this.st.countLeaving(ctx, a, &Leaving{TypeNo: 9999, Whole: true}, AcceptCountLimit); err == nil {
		t.Fatal("a count of a table that is not there")
	}
	if err := this.st.countLeaving(ctx, a, &Leaving{TypeNo: server.TypeNo, state: []int{99999}}, AcceptCountLimit); err == nil {
		t.Fatal("a count of a column that is not there")
	}

	sxRun(t, r.admin, `INSERT INTO kg_deleting (kg_id, started_at) VALUES ($1, now())`, r.kg.String())
	if _, err := this.st.DefinitionEvents(ctx, r.kg); kernel.CodeOf(err) != graph.CodeKGNotFound {
		t.Fatalf("the record of a KG being deleted: %v", err)
	}
}
