package pgingest

import (
	"fmt"
	"slices"
	"sort"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// idnWithExceptions is idnPipeline with the decisions of people given to the identification.
func idnWithExceptions(s *rdfSetup, t *testing.T, texts pgiTexts, rows []ingest.IdentityException) ingest.IdentifyCounts {
	t.Helper()
	l := s.e.open(t, s.kg, s.plan.Source.ID, "server-a")
	if _, err := s.e.st.Receive(s.e.ctx, l, ingest.Intake{Reader: texts, Plan: s.plan, Options: ingest.PageOptions{MaxRows: 2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ingest.RunRawDiff(s.e.ctx, s.e.st, l, s.rdfStart(rdfT0, 0)); err != nil {
		t.Fatal(err)
	}
	start := idnStart(s, 0, 1)
	start.Exceptions = rows
	counts, err := ingest.RunIdentify(s.e.ctx, s.e.st, l, start, ingest.NewPlanKeys(map[int64]*ingest.Plan{s.ref.SrcNo: s.plan}))
	if err != nil {
		t.Fatal(err)
	}
	return counts
}

const (
	idnUUIDKey   = "pr.physical_server.system_uuid"
	idnSerialKey = "pr.serialized.manufacturer+pr.serialized.serial_number"
)

func idnKey(t *testing.T, name string, values ...string) ingest.KeyHash {
	t.Helper()
	h, ok := ingest.ExceptionKeyHash(name, joinValues(values))
	if !ok {
		t.Fatalf("no signature for %s", name)
	}
	return h
}

func joinValues(values []string) string {
	out := ""
	for i, v := range values {
		if i > 0 {
			out += model.KeyValueSeparator
		}
		out += v
	}
	return out
}

// [REQ-1706]
func TestIdnTwoKeysOfAPairThatIsOneThingJoinAndOfAPairThatIsTwoThingsAreKeptApartWhenTheKGIsMadeAgain(t *testing.T) {
	rows := []string{"A,sn1,Zorvane,u1", "B,sn2,Zorvane,u2", "Q,sn5,Zorvane,u5", "P,snP,Zorvane,u5"}
	exc := []ingest.IdentityException{
		// A and B were decided to be one thing: a key of each is an edge
		{TypeNo: idnServerTypeNo(t), A: idnKey(t, idnUUIDKey, "u1"), B: idnKey(t, idnUUIDKey, "u2"), Same: true},
		// the serial of Q (tidied as the model tidies it) and the uuid it also gives are of two things: a record may not hold both
		{TypeNo: idnServerTypeNo(t), A: idnKey(t, idnSerialKey, "Zorvane", "SN5"), B: idnKey(t, idnUUIDKey, "u5")},
	}
	// with no decision Q and P share the uuid, and A and B share nothing
	s := rdfNew(t, pgiPlan(t, idnServerSource, idnServerMapping))
	idnPipeline(s, t, idnServers(rows...), rdfT0, 0)
	plain := idnBounds(s, t)
	if idnRefOf(plain, "ds_s", "A") == idnRefOf(plain, "ds_s", "B") || idnRefOf(plain, "ds_s", "Q") != idnRefOf(plain, "ds_s", "P") {
		t.Fatalf("the world the decisions change is not as the test thinks: %+v", plain)
	}

	s = rdfNew(t, pgiPlan(t, idnServerSource, idnServerMapping))
	counts := idnWithExceptions(s, t, idnServers(rows...), exc)
	bs := idnBounds(s, t)
	if idnRefOf(bs, "ds_s", "A") == "" || idnRefOf(bs, "ds_s", "A") != idnRefOf(bs, "ds_s", "B") {
		t.Errorf("A and B were decided to be one thing and are %s and %s", idnRefOf(bs, "ds_s", "A"), idnRefOf(bs, "ds_s", "B"))
	}
	if q, p := idnRefOf(bs, "ds_s", "Q"), idnRefOf(bs, "ds_s", "P"); q == "" || p == "" || q == p {
		t.Errorf("Q and P were decided to be two things and are %s and %s", q, p)
	}
	if counts.NewObjects != 3 {
		t.Errorf("%+v", counts)
	}
	if n := s.e.count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_problem p JOIN "s_%d".calc_record c ON c.rid = p.rid WHERE p.kind = 'identity_conflict' AND c.key = 'Q'`, s.ref.KGNo, s.ref.KGNo)); n != 1 {
		t.Errorf("the conflict of Q is told %d times", n)
	}
	if n := s.e.count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_problem WHERE reason LIKE '%%u5%%' OR reason LIKE '%%sn5%%'`, s.ref.KGNo)); n != 0 {
		t.Errorf("a problem names a value of a key: %d", n)
	}
}

func idnServerTypeNo(t *testing.T) int {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	ot, ok := reg.ObjectTypeByName("PhysicalServer")
	if !ok {
		t.Fatal("no PhysicalServer")
	}
	return ot.TypeNo
}

// idnContent is what a KG says of the objects of a type, without their ids: the names, the attributes but the name, and the identifiers, each as a line, sorted.
func idnContent(t *testing.T, s *rdfSetup, reg *model.Registry) []string {
	t.Helper()
	snap, err := s.e.pst.Snapshot(s.e.ctx, graph.ReadPoint{KG: s.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := snap.ScanObjects(s.e.ctx, graph.ObjectID{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, o := range rows {
		attrs := map[int]any{}
		for no, a := range o.Attrs {
			attrs[no] = a.Value
		}
		ids, err := snap.(graph.IdentifierLister).IdentifiersOf(s.e.ctx, o.ID)
		if err != nil {
			t.Fatal(err)
		}
		var idl []string
		for _, r := range ids {
			idl = append(idl, r.Scheme+"="+r.Value)
		}
		sort.Strings(idl)
		out = append(out, fmt.Sprintf("type %d attrs %v ids %v refs %d", o.TypeNo, attrs, idl, len(o.SourceRefs)))
	}
	sort.Strings(out)
	return out
}

// [REQ-1706]
// A KG made again from the sources, with the decisions of people given to the identification, has the content of the KG a merge of the job that applies the decisions made: the pair
// that was decided to be one thing is one object with the keys and the values of both, and the survivor keeps its id.
func TestIdnAKGMadeAgainFromTheSourcesHasTheContentOfTheMergeOfTheDecision(t *testing.T) {
	rows := []string{"A,sn1,Zorvane,u1", "B,sn2,Zorvane,u2", "C,sn3,Zorvane,u3"}
	plan := func() *ingest.Plan { return pgiPlan(t, idnServerSource, idnKeyedMapping) }
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	server, _ := reg.ObjectTypeByName("PhysicalServer")

	// the KG that was made first: three servers, and the people decide that A and B are one thing
	first := rdfNew(t, plan())
	v := flwServerOf(first, t, "server-a", nil)
	flwWhole(v, t, idnServers(rows...), rdfT0)
	snap, err := first.e.pst.Snapshot(first.e.ctx, graph.ReadPoint{KG: first.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	objs, err := snap.ScanObjects(first.e.ctx, graph.ObjectID{}, 1000)
	if err != nil || len(objs) != 3 {
		t.Fatalf("the KG before the decision: %d objects, %v", len(objs), err)
	}
	var ids []graph.ObjectID
	for _, o := range objs {
		if o.Name == "A" || o.Name == "B" {
			ids = append(ids, o.ID)
		}
	}
	keys, err := duplicates.StrongKeysOf(first.e.ctx, reg, snap, server.ID, ids...)
	if err != nil || len(keys) == 0 {
		t.Fatalf("the keys of the pair: %v %v", keys, err)
	}
	x, y := duplicates.Pair(ids[0], ids[1])
	row := duplicates.ExceptionRow{Pair: []string{x.String(), y.String()}, Verdict: duplicates.VerdictSame, Survivor: x.String(), Reason: "one chassis", Keys: keys}
	decisions := &duplicates.StaticDecisions{}
	decisions.Set(duplicates.Decision{TypeID: server.ID.String(), TypeName: server.Name, Row: row})
	job := &duplicates.Reconciler{Reg: func() *model.Registry { return reg }, Reader: first.e.pst, Writer: v.app, Decisions: decisions, Ledger: duplicates.NewMemLedger(),
		Cands: duplicates.NewMemStore(), Clock: v.clock}
	if sum, err := job.Pass(first.e.ctx, first.kg.ID); err != nil || sum.Merged != 1 {
		t.Fatalf("the merge: %+v %v", sum, err)
	}
	merged := idnContent(t, first, reg)
	if len(merged) != 2 {
		t.Fatalf("the KG after the merge has %d objects: %v", len(merged), merged)
	}

	// the same sources, a KG made from nothing, the decision read by the identification
	var edge ingest.IdentityException
	edge.TypeNo, edge.Same = server.TypeNo, true
	var mine, theirs []ingest.KeyHash
	for _, k := range keys {
		h, ok := ingest.ExceptionKeyHash(k.Scheme, k.Value)
		if !ok {
			continue
		}
		if k.Object == x.String() {
			mine = append(mine, h)
		} else {
			theirs = append(theirs, h)
		}
	}
	if len(mine) == 0 || len(theirs) == 0 {
		t.Fatalf("the pair has no key the identification finds: %v", keys)
	}
	edge.A, edge.B, edge.Prefer = mine[0], theirs[0], mine
	again := rdfNew(t, plan())
	w := flwServerOf(again, t, "server-b", nil)
	w.plans.WithExceptions([]ingest.IdentityException{edge})
	flwWhole(w, t, idnServers(rows...), rdfT0)
	rebuilt := idnContent(t, again, reg)
	if !slices.Equal(merged, rebuilt) {
		t.Errorf("the KG made again is not the KG the decision made:\n merged  %v\n rebuilt %v", merged, rebuilt)
	}
	snap2, err := again.e.pst.Snapshot(again.e.ctx, graph.ReadPoint{KG: again.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := snap2.Object(again.e.ctx, x); err != nil || !found {
		t.Errorf("the survivor %s is not in the KG made again: %v", x, err)
	}
}

// idnKeyedMapping is idnServerMapping with the properties of the keys given a value as well, so that the objects have the keys the decisions keep.
const idnKeyedMapping = `{"feeds":[
 {"id":"f_s","dataset":"ds_s","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"serial_number","column":"serial"},{"attribute":"system_uuid","column":"uuid"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1},
              {"components":[{"property":"system_uuid","column":"uuid"}],"priority":2}]}]}`
