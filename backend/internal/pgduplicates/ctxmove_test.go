package pgduplicates_test

import (
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgduplicates"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// What a merge does to the lines of the identification index that hang from the absorbed object (ADR-0263): the children whose key has the absorbed object for a parent are
// found again under the survivor. Every helper the tests add starts with cmv. The data is made up.

// cmvKG is the storage schema of the KG of the rig.
func (r *rig) cmvSchema() string {
	r.t.Helper()
	var no int64
	if err := r.db.QueryRowContext(r.ctx, `SELECT kg_no FROM kg_catalog WHERE kg_id = $1`, r.kg.ID.String()).Scan(&no); err != nil {
		r.t.Fatal(err)
	}
	return pgschema.SchemaName(no)
}

// cmvLines are all the lines of the index, as "type/context object/signature>object", sorted; a context that is an object is told by its id.
func (r *rig) cmvLines() []string {
	r.t.Helper()
	s := r.cmvSchema()
	rows, err := r.db.QueryContext(r.ctx, `SELECT k.type_no, COALESCE(c.ref, ''), encode(k.sig_hash, 'hex'), o.ref FROM `+pgschema.Qualified(s, pgschema.TableObjectKey)+` k
		JOIN `+pgschema.Qualified(s, pgschema.TableObject)+` o ON o.obj_no = k.obj_no LEFT JOIN `+pgschema.Qualified(s, pgschema.TableObject)+` c ON c.obj_no = k.ctx_no ORDER BY 1, 2, 3, 4`)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var typ int
		var ctx, sig, obj string
		if err := rows.Scan(&typ, &ctx, &sig, &obj); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d/%s/%s>%s", typ, ctx, sig, obj))
	}
	return out
}

// cmvLinesOf are the lines of the objects of one type that point to the object, as "context object/signature".
func (r *rig) cmvLinesOf(obj graph.ObjectID) []string {
	r.t.Helper()
	var out []string
	for _, l := range r.cmvLines() {
		if strings.HasSuffix(l, ">"+obj.String()) {
			_, rest, _ := strings.Cut(l, "/")
			out = append(out, rest[:strings.LastIndex(rest, ">")])
		}
	}
	return out
}

// cmvChild is the upsert of a child whose key has the contexts (each a link type and its parent) and the name.
func (r *rig) cmvChild(typeName, name string, contexts [][2]string, props map[string]string) (graph.ObjectUpsert, graph.ObjectID) {
	r.t.Helper()
	ot, ok := r.fx.Reg.ObjectTypeByName(typeName)
	if !ok {
		r.t.Fatalf("no type %s", typeName)
	}
	var key []graph.KeyPart
	for _, c := range contexts {
		id, err := kernel.ParseID[graph.ObjectKind](c[1])
		if err != nil {
			r.t.Fatal(err)
		}
		key = append(key, graph.KeyPart{Kind: graph.PartContext, Ref: c[0], Objects: []graph.ObjectID{id}})
	}
	for _, p := range []string{"pr.cpu.socket_id", "pr.common.name"} {
		if v, ok := props[p]; ok {
			key = append(key, graph.KeyPart{Kind: graph.PartProperty, Ref: p, Value: v})
		}
	}
	u := graph.ObjectUpsert{Type: ot.ID, Name: name, Key: key}
	id, err := graph.NewObjectID(ot.ID, key)
	if err != nil {
		r.t.Fatal(err)
	}
	return u, id
}

// cmvLink is the link of a child to a parent that the key of the child declares.
func (r *rig) cmvLink(typeName string, src, dst graph.ObjectID) graph.LinkUpsert {
	r.t.Helper()
	lt, ok := r.fx.Reg.LinkTypeByName(typeName)
	if !ok {
		r.t.Fatalf("no link type %s", typeName)
	}
	return graph.LinkUpsert{Type: lt.ID, Src: src, Dst: dst, Grade: model.GradeFact, Basis: model.BasisConfigured}
}

// cmvApply applies the objects and the links in one batch.
func (r *rig) cmvApply(objs []graph.ObjectUpsert, links ...graph.LinkUpsert) {
	r.t.Helper()
	if _, err := r.app.Apply(r.ctx, r.kg.ID, r.lease, graph.Batch{Objects: objs, Links: links}); err != nil {
		r.t.Fatal(err)
	}
}

// cmvMerge merges the first server into the second and gives the job, the rows and the store to go on with.
type cmvJob struct {
	job   *duplicates.Reconciler
	rows  *duplicates.StaticDecisions
	store *dupStore
	row   func(verdict string) duplicates.Decision
}

func (r *rig) cmvDecide(a, b graph.ObjectUpsert, survivor graph.ObjectUpsert) (*cmvJob, graph.ObjectID, graph.ObjectID) {
	r.t.Helper()
	aid, _ := graph.NewObjectID(a.Type, a.Key)
	bid, _ := graph.NewObjectID(b.Type, b.Key)
	sid := aid
	if survivor.Name == b.Name {
		sid = bid
	}
	rows, store := &duplicates.StaticDecisions{}, newDupStore(r)
	job := r.job(rows, store)
	server, _ := r.fx.Reg.ObjectTypeByName("PhysicalServer")
	x, y := duplicates.Pair(aid, bid)
	return &cmvJob{job: job, rows: rows, store: store, row: func(verdict string) duplicates.Decision {
		return duplicates.Decision{TypeID: server.ID.String(), TypeName: "PhysicalServer", Row: duplicates.ExceptionRow{Pair: []string{x.String(), y.String()}, Verdict: verdict, Survivor: sid.String(), Reason: "one chassis"}}
	}}, aid, bid
}

// cmvWorld is two servers a (by serial) and b (by uuid) with children of a: a processor (the key has one context, the server) and a deployment of an image on it (the key has two
// contexts, the image and then the server).
type cmvWorld struct {
	r            *rig
	a, b         graph.ObjectUpsert
	aid, bid     graph.ObjectID
	cpu, dep     graph.ObjectUpsert
	cpuID, depID graph.ObjectID
	imageID      graph.ObjectID
}

func cmvNew(t *testing.T) *cmvWorld {
	t.Helper()
	r := newRig(t)
	w := &cmvWorld{r: r, a: r.bySerial("SN-1", "192.0.2.10"), b: r.byName("srv-1.example.test", "192.0.2.11")}
	w.aid, _ = graph.NewObjectID(w.a.Type, w.a.Key)
	w.bid, _ = graph.NewObjectID(w.b.Type, w.b.Key)
	it, _ := r.fx.Reg.ObjectTypeByName("ContainerImage")
	imageKey := []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.container_image.digest", Value: "sha256:0001"}}
	w.imageID, _ = graph.NewObjectID(it.ID, imageKey)
	image := graph.ObjectUpsert{Type: it.ID, Name: "image", Key: imageKey}
	w.cpu, w.cpuID = r.cmvChild("Cpu", "cpu0", [][2]string{{"lt.part_of", w.aid.String()}}, map[string]string{"pr.cpu.socket_id": "0"})
	w.dep, w.depID = r.cmvChild("SoftwareDeployment", "dep1", [][2]string{{"lt.deploys", w.imageID.String()}, {"lt.runs_on", w.aid.String()}}, map[string]string{"pr.common.name": "dep1"})
	r.cmvApply([]graph.ObjectUpsert{w.a, w.b, image, w.cpu, w.dep}, r.cmvLink("PART_OF", w.cpuID, w.aid), r.cmvLink("DEPLOYS", w.depID, w.imageID), r.cmvLink("RUNS_ON", w.depID, w.aid))
	if err := r.app.Release(r.ctx, r.lease); err != nil {
		t.Fatal(err)
	}
	return w
}

// A merge of two servers lets the children of the absorbed one be found under the survivor: the child whose key has one context and the child whose key has two have a line under
// the survivor, and the lines they had stay. A pass again changes nothing. A split takes the lines the merge made away, and the index is what it was before the merge.
//
// [REQ-1988] [REQ-1989]
func TestCmvAMergeLetsTheChildrenOfTheAbsorbedParentBeFoundUnderTheSurvivorAndASplitTakesThatBack(t *testing.T) {
	w := cmvNew(t)
	r := w.r
	before, depBefore := r.cmvLines(), r.cmvLinesOf(w.depID)
	if n := len(r.cmvLinesOf(w.cpuID)) + len(depBefore); n != 2 {
		t.Fatalf("the children have %d lines before the merge, wanted 1 each", n)
	}
	j, _, _ := r.cmvDecide(w.a, w.b, w.b)
	j.rows.Set(j.row("same"))
	sum, err := j.job.Pass(r.ctx, r.kg.ID)
	if err != nil || sum.Merged != 1 {
		t.Fatalf("merge: %+v %v", sum, err)
	}
	if sum.Recontexted != 2 || sum.Collided != 0 {
		t.Errorf("the pass says it moved %d lines and merged %d pairs of children, wanted 2 and 0", sum.Recontexted, sum.Collided)
	}
	cpu, dep := r.cmvLinesOf(w.cpuID), r.cmvLinesOf(w.depID)
	if len(cpu) != 2 || len(dep) != 2 {
		t.Fatalf("after the merge the processor has the lines %v and the deployment %v, wanted two each (the line it had and the line under the survivor)", cpu, dep)
	}
	if !strings.HasPrefix(cpu[0], w.aid.String()) && !strings.HasPrefix(cpu[1], w.aid.String()) || !strings.HasPrefix(cpu[0], w.bid.String()) && !strings.HasPrefix(cpu[1], w.bid.String()) {
		t.Errorf("the lines of the processor are %v, wanted one under each server", cpu)
	}
	// the line of the deployment under the survivor is the line it had with the second parent changed from the absorbed server to the survivor, so that the key the source
	// gives after the merge finds it
	_, was, _ := strings.Cut(depBefore[0], "/")
	want := fmt.Sprintf("%x", graph.RekeyParent(mustHex(t, was), 2, w.aid.String(), w.bid.String()))
	found := false
	for _, l := range dep {
		if _, sig, _ := strings.Cut(l, "/"); sig == want {
			found = true
		}
	}
	if !found {
		t.Errorf("the lines of the deployment are %v, none is the first with the second parent changed (%s)", dep, want)
	}
	if sum, err = j.job.Pass(r.ctx, r.kg.ID); err != nil || sum.Merged != 0 || sum.Recontexted != 0 {
		t.Fatalf("a pass again: %+v %v", sum, err)
	}
	if again := r.cmvLines(); len(again) != len(before)+2 { // each child has one line more
		t.Errorf("the index has %d lines after the merge, wanted %d", len(again), len(before)+2)
	}
	j.rows.Set(j.row("different"))
	if sum, err = j.job.Pass(r.ctx, r.kg.ID); err != nil || sum.Split != 1 {
		t.Fatalf("split: %+v %v", sum, err)
	}
	if after := r.cmvLines(); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Errorf("the index after the split is not the one before the merge:\n%s\nwas\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The children of the two servers that have one key under the survivor are one thing by their key, as a build from nothing would make them: the merge of the parents merges them
// too and counts it, and a split of the parents gives back two children.
//
// [REQ-1988] [REQ-1989]
func TestCmvTwoChildrenThatHaveOneKeyUnderTheSurvivorAreMergedWithTheirParentsAndSplitWithThem(t *testing.T) {
	r := newRig(t)
	a, b := r.bySerial("SN-1", "192.0.2.10"), r.byName("srv-1.example.test", "192.0.2.11")
	aid, _ := graph.NewObjectID(a.Type, a.Key)
	bid, _ := graph.NewObjectID(b.Type, b.Key)
	c1, c1id := r.cmvChild("Cpu", "cpu0 of a", [][2]string{{"lt.part_of", aid.String()}}, map[string]string{"pr.cpu.socket_id": "0"})
	c2, c2id := r.cmvChild("Cpu", "cpu0 of b", [][2]string{{"lt.part_of", bid.String()}}, map[string]string{"pr.cpu.socket_id": "0"})
	r.cmvApply([]graph.ObjectUpsert{a, b, c1, c2}, r.cmvLink("PART_OF", c1id, aid), r.cmvLink("PART_OF", c2id, bid))
	if err := r.app.Release(r.ctx, r.lease); err != nil {
		t.Fatal(err)
	}
	j, _, _ := r.cmvDecide(a, b, b)
	j.rows.Set(j.row("same"))
	sum, err := j.job.Pass(r.ctx, r.kg.ID)
	if err != nil || sum.Merged != 2 {
		t.Fatalf("merge: %+v %v", sum, err)
	}
	if sum.Collided != 1 || sum.Recontexted != 0 {
		t.Errorf("the pass says it moved %d lines and merged %d pairs of children, wanted 0 and 1", sum.Recontexted, sum.Collided)
	}
	recs, err := j.store.Records(r.ctx, r.kg.ID)
	if err != nil || len(recs) != 2 {
		t.Fatalf("the records: %+v %v", recs, err)
	}
	var child duplicates.MergeRecord
	for _, rec := range recs {
		if rec.Cause != "" {
			child = rec
		}
	}
	if child.Cause != aid.String() || child.Absorbed != c1id.String() || child.Survivor != c2id.String() {
		t.Errorf("the merge of the children is %+v, wanted %s into %s caused by %s", child, c1id, c2id, aid)
	}
	cpu, _ := r.fx.Reg.ObjectTypeByName("Cpu")
	x, y := duplicates.Pair(c1id, c2id)
	if _, ok, err := j.store.Get(r.ctx, r.kg.ID, duplicates.CandidateID(cpu.ID.String(), x, y)); err != nil || ok {
		t.Errorf("the two processors are a candidate a person is asked about: %v %v", ok, err)
	}
	if sum, err = j.job.Pass(r.ctx, r.kg.ID); err != nil || sum.Collided != 0 || sum.Merged != 0 {
		t.Fatalf("a pass again merges again: %+v %v", sum, err)
	}
	j.rows.Set(j.row("different"))
	if sum, err = j.job.Pass(r.ctx, r.kg.ID); err != nil || sum.Split != 1 {
		t.Fatalf("split: %+v %v", sum, err)
	}
	recs, _ = j.store.Records(r.ctx, r.kg.ID)
	for _, rec := range recs {
		if rec.State != duplicates.MergeSplit {
			t.Errorf("after the split of the parents the merge of %s is %s", rec.Absorbed, rec.State)
		}
	}
	if len(r.cmvLinesOf(c1id)) != 1 || len(r.cmvLinesOf(c2id)) != 1 {
		t.Errorf("after the split the processors have the lines %v and %v, wanted their own", r.cmvLinesOf(c1id), r.cmvLinesOf(c2id))
	}
}

// A KG that was merged before this change has children with no line under the survivor, and a run may have made a child there: the first pass after the upgrade gives the lines
// that can be given, raises the pairs that cannot and deletes nothing.
//
// [REQ-1989]
func TestCmvAKgMergedBeforeTheChangeIsMendedOnceAndNothingIsDeleted(t *testing.T) {
	r := newRig(t)
	a, b := r.bySerial("SN-1", "192.0.2.10"), r.byName("srv-1.example.test", "192.0.2.11")
	aid, _ := graph.NewObjectID(a.Type, a.Key)
	bid, _ := graph.NewObjectID(b.Type, b.Key)
	c1, c1id := r.cmvChild("Cpu", "cpu0", [][2]string{{"lt.part_of", aid.String()}}, map[string]string{"pr.cpu.socket_id": "0"})
	c2, c2id := r.cmvChild("Cpu", "cpu1", [][2]string{{"lt.part_of", aid.String()}}, map[string]string{"pr.cpu.socket_id": "1"})
	r.cmvApply([]graph.ObjectUpsert{a, b, c1, c2}, r.cmvLink("PART_OF", c1id, aid), r.cmvLink("PART_OF", c2id, aid))
	if err := r.app.Release(r.ctx, r.lease); err != nil {
		t.Fatal(err)
	}
	j, _, _ := r.cmvDecide(a, b, b)
	j.rows.Set(j.row("same"))
	if sum, err := j.job.Pass(r.ctx, r.kg.ID); err != nil || sum.Merged != 1 || sum.Recontexted != 2 {
		t.Fatalf("merge: %+v %v", sum, err)
	}
	// the state a release before this change left: the lines of the children under the survivor are not there, the record does not know of them, and a run made a new
	// processor for the first socket under the survivor
	s := r.cmvSchema()
	if _, err := r.db.ExecContext(r.ctx, `DELETE FROM `+pgschema.Qualified(s, pgschema.TableObjectKey)+` WHERE ctx_no = (SELECT obj_no FROM `+pgschema.Qualified(s, pgschema.TableObject)+` WHERE ref = $1) AND type_no = (SELECT type_no FROM `+pgschema.Qualified(s, pgschema.TableObject)+` WHERE ref = $2)`, bid.String(), c1id.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.ExecContext(r.ctx, `UPDATE dup_merge SET moves = NULL WHERE kg_id = $1`, r.kg.ID.String()); err != nil {
		t.Fatal(err)
	}
	lease, err := r.app.Acquire(r.ctx, r.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	c3, _ := r.cmvChild("Cpu", "cpu0 made after", [][2]string{{"lt.part_of", bid.String()}}, map[string]string{"pr.cpu.socket_id": "0"})
	if _, err := r.app.Apply(r.ctx, r.kg.ID, lease, graph.Batch{Objects: []graph.ObjectUpsert{c3}}); err != nil {
		t.Fatal(err)
	}
	_ = r.app.Release(r.ctx, lease)
	sum, err := j.job.Pass(r.ctx, r.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Recontexted != 1 || sum.Collided != 1 {
		t.Errorf("the first pass after the upgrade moved %d lines and merged %d pairs of children, wanted 1 and 1: %+v", sum.Recontexted, sum.Collided, sum)
	}
	if n := len(r.cmvLinesOf(c2id)); n != 2 {
		t.Errorf("the second processor has %d lines, wanted its own and one under the survivor", n)
	}
	if recs, err := j.store.Records(r.ctx, r.kg.ID); err != nil || len(recs) != 2 {
		t.Errorf("the old and the new processor of the first socket are not merged: %+v %v", recs, err)
	}
	for _, id := range []graph.ObjectID{c2id} {
		if len(r.cmvLinesOf(id)) == 0 {
			t.Errorf("an object lost its lines: %s", id)
		}
	}
	if sum, err = j.job.Pass(r.ctx, r.kg.ID); err != nil || sum.Recontexted != 0 || sum.Collided != 0 {
		t.Fatalf("a second pass does the work again: %+v %v", sum, err)
	}
}

// The child of a merged object is the same object, so the lines of its own children need no line: of a site, a building, a floor and a room the merge of two sites gives the
// building a line under the survivor and does not touch the lines of the floor and of the room, which hang from objects that stay.
//
// [REQ-1988]
func TestCmvTheLinesOfTheGrandchildrenOfAMergedObjectAreNotTouched(t *testing.T) {
	r := newRig(t)
	site := func(code string) (graph.ObjectUpsert, graph.ObjectID) {
		ot, _ := r.fx.Reg.ObjectTypeByName("Site")
		key := []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.site.site_code", Value: code}}
		id, err := graph.NewObjectID(ot.ID, key)
		if err != nil {
			t.Fatal(err)
		}
		return graph.ObjectUpsert{Type: ot.ID, Name: code, Key: key}, id
	}
	a, aid := site("S-A")
	b, bid := site("S-B")
	bld, bldID := r.cmvChild("Building", "b1", [][2]string{{"lt.located_in", aid.String()}}, map[string]string{"pr.common.name": "b1"})
	fl, flID := r.cmvChild("Floor", "f1", [][2]string{{"lt.located_in", bldID.String()}}, map[string]string{"pr.common.name": "f1"})
	rm, rmID := r.cmvChild("Room", "r1", [][2]string{{"lt.located_in", flID.String()}}, map[string]string{"pr.common.name": "r1"})
	r.cmvApply([]graph.ObjectUpsert{a, b, bld, fl, rm}, r.cmvLink("LOCATED_IN", bldID, aid), r.cmvLink("LOCATED_IN", flID, bldID), r.cmvLink("LOCATED_IN", rmID, flID))
	if err := r.app.Release(r.ctx, r.lease); err != nil {
		t.Fatal(err)
	}
	floor, room := r.cmvLinesOf(flID), r.cmvLinesOf(rmID)
	rows, store := &duplicates.StaticDecisions{}, newDupStore(r)
	job := r.job(rows, store)
	x, y := duplicates.Pair(aid, bid)
	rows.Set(duplicates.Decision{TypeID: a.Type.String(), TypeName: "Site", Row: duplicates.ExceptionRow{Pair: []string{x.String(), y.String()}, Verdict: "same", Survivor: bid.String(), Reason: "one site"}})
	sum, err := job.Pass(r.ctx, r.kg.ID)
	if err != nil || sum.Merged != 1 || sum.Recontexted != 1 || sum.Collided != 0 {
		t.Fatalf("merge: %+v %v", sum, err)
	}
	if n := len(r.cmvLinesOf(bldID)); n != 2 {
		t.Errorf("the building has %d lines after the merge, wanted its own and one under the survivor", n)
	}
	if got := r.cmvLinesOf(flID); strings.Join(got, ",") != strings.Join(floor, ",") {
		t.Errorf("the lines of the floor are %v after the merge, were %v", got, floor)
	}
	if got := r.cmvLinesOf(rmID); strings.Join(got, ",") != strings.Join(room, ",") {
		t.Errorf("the lines of the room are %v after the merge, were %v", got, room)
	}
}

var _ = pgduplicates.NewStore

// Three servers merged one after the other, each with a processor of one key (socket 0): the merges raise a pair each (the processor under the survivor and the one of the server
// absorbed), so a person decides two pairs for three processors, one at a time, and nothing is merged or made by the pass (ADR-0264, the guide of the operation).
//
// [REQ-1989]
func TestCmvThreeChildrenOfOneKeyUnderThreeMergedServersAreRaisedAsTwoPairs(t *testing.T) {
	r := newRig(t)
	a, b := r.bySerial("SN-1", "192.0.2.10"), r.byName("srv-1.example.test", "192.0.2.11")
	c := r.byName("srv-2.example.test", "192.0.2.12")
	ids := map[string]graph.ObjectID{}
	var objs []graph.ObjectUpsert
	var links []graph.LinkUpsert
	for _, s := range []graph.ObjectUpsert{a, b, c} {
		id, _ := graph.NewObjectID(s.Type, s.Key)
		ids[s.Name] = id
		cpu, cid := r.cmvChild("Cpu", "cpu0 of "+s.Name, [][2]string{{"lt.part_of", id.String()}}, map[string]string{"pr.cpu.socket_id": "0"})
		ids["cpu of "+s.Name] = cid
		objs = append(objs, s, cpu)
		links = append(links, r.cmvLink("PART_OF", cid, id))
	}
	r.cmvApply(objs, links...)
	if err := r.app.Release(r.ctx, r.lease); err != nil {
		t.Fatal(err)
	}
	var store *dupStore
	for _, from := range []graph.ObjectUpsert{a, c} {
		j, _, _ := r.cmvDecide(from, b, b)
		j.rows.Set(j.row("same"))
		sum, err := j.job.Pass(r.ctx, r.kg.ID)
		if err != nil || sum.Merged != 1 || sum.Collided != 1 || sum.Recontexted != 0 {
			t.Fatalf("the merge of %s: %+v %v, wanted one merge and one pair raised", from.Name, sum, err)
		}
		store = j.store
	}
	cpu, _ := r.fx.Reg.ObjectTypeByName("Cpu")
	survivor := ids["cpu of "+b.Name]
	for _, other := range []string{a.Name, c.Name} {
		x, y := duplicates.Pair(survivor, ids["cpu of "+other])
		got, ok, err := store.Get(r.ctx, r.kg.ID, duplicates.CandidateID(cpu.ID.String(), x, y))
		if err != nil || !ok || got.State != duplicates.StateOpen {
			t.Errorf("the processor of %s and the one under the survivor are not an open pair: %+v %v %v", other, got, ok, err)
		}
	}
	if n := len(r.cmvLinesOf(survivor)); n != 1 {
		t.Errorf("the processor under the survivor has %d lines, wanted its own only", n)
	}
}
