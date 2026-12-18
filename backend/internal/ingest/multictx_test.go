package ingest

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The keys that begin with several contexts (ADR-0262): the limit of a scheduler for a project, a deployment of an artifact on a target, the scope of an agent
// over a target. Every helper, constant and type starts with mcx.

const mcxSource = `{"id":"src_lim","adapter":"file","datasets":[
 {"id":"ds_limits","parser":"csv","natural_key":["row_id"],"columns":[{"name":"row_id"},{"name":"family"},{"name":"cluster"},{"name":"project"},{"name":"kind"},{"name":"amount"}]},
 {"id":"ds_scopes","parser":"csv","natural_key":["row_id"],"columns":[{"name":"row_id"},{"name":"agent"},{"name":"project"},{"name":"task"}]}]}`

// mcxSchedulerKey and mcxProjectKey are the keys of the two parents of a limit, as the row of a limit gives them.
var (
	mcxSchedulerKey = sxKey(sxProp("scheduler_family", "family"), sxProp("cluster_name", "cluster"))
	mcxProjectKey   = sxKey(sxProp("project_code", "project"))
)

func mcxLimitFeed(components ...string) string {
	return `{"id":"f_limit","dataset":"ds_limits","object_type":"UsageLimit","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"row_id"},{"attribute":"amount","column":"amount"}],"identity":[` + sxKey(components...) + `]}`
}

func mcxLimitKey() []string {
	return []string{sxCtx("MANAGED_BY", "Scheduler", mcxSchedulerKey), sxCtx("APPLIES_TO", "Project", mcxProjectKey), sxProp("limit_kind", "kind")}
}

// [REQ-1980]
func TestCompileScaleReadsAKeyWithTwoContextsOfTheModel(t *testing.T) {
	plan, err := sxCompile(t, mcxSource, sxMapping(mcxLimitFeed(mcxLimitKey()...), ""), true)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if _, err := sxCompile(t, mcxSource, sxMapping(mcxLimitFeed(mcxLimitKey()...), ""), false); err == nil {
		t.Fatal("the compile of the current flow accepted a context key")
	}
	k := plan.feeds[0].keys[0]
	ctxs := k.ctxs()
	if len(ctxs) != 2 || ctxs[0].link.Name != "MANAGED_BY" || ctxs[0].parent.Name != "Scheduler" || ctxs[1].link.Name != "APPLIES_TO" || ctxs[1].parent.Name != "Project" || len(k.parts) != 1 {
		t.Fatalf("a limit is unique inside its scheduler and the target it applies to: %+v", k)
	}
	// the two links of the contexts are two definitions of the links the contexts declare, each for the key and the context it is
	links := plan.contextLinks()
	if len(links) != 2 || links[0].lt.Name != "MANAGED_BY" || links[1].lt.Name != "APPLIES_TO" {
		t.Fatalf("one link for each context: %+v", links)
	}
	if o, b := SplitContextKey(links[0].keys[0]); o != 0 || b != 0 {
		t.Errorf("the first context of the first key: %d %d", o, b)
	}
	if o, b := SplitContextKey(links[1].keys[0]); o != 0 || b != 1 {
		t.Errorf("the second context of the first key: %d %d", o, b)
	}
}

// [REQ-1980]
func TestCompileScaleRefusesTheContextsOfAKeyThatAreNotTheModelsInTheOrderOfTheModel(t *testing.T) {
	cases := []struct{ name, key, want string }{
		{"the contexts in another order", sxKey(sxCtx("APPLIES_TO", "Project", mcxProjectKey), sxCtx("MANAGED_BY", "Scheduler", mcxSchedulerKey), sxProp("limit_kind", "kind")), "mapping.identity.no_such_key /feeds/0/identity/0/components"},
		{"one context of two", sxKey(sxCtx("APPLIES_TO", "Project", mcxProjectKey), sxProp("limit_kind", "kind")), "mapping.identity.no_such_key /feeds/0/identity/0/components"},
		{"a property between the contexts", sxKey(sxCtx("MANAGED_BY", "Scheduler", mcxSchedulerKey), sxProp("limit_kind", "kind"), sxCtx("APPLIES_TO", "Project", mcxProjectKey)), "mapping.identity.context_component_invalid /feeds/0/identity/0/components/2"},
		{"a second context that the parent type does not allow", sxKey(sxCtx("MANAGED_BY", "Scheduler", mcxSchedulerKey), sxCtx("APPLIES_TO", "Region", sxKey(sxProp("code", "project"))), sxProp("limit_kind", "kind")), "mapping.identity.context_link_not_allowed /feeds/0/identity/0/components/1/context"},
		{"a second parent whose column the dataset lacks", sxKey(sxCtx("MANAGED_BY", "Scheduler", mcxSchedulerKey), sxCtx("APPLIES_TO", "Project", sxKey(sxProp("project_code", "projectt"))), sxProp("limit_kind", "kind")), "mapping.identity.component_unknown_column /feeds/0/identity/0/components/1/parent/identity/components/0/column"},
	}
	for _, c := range cases {
		feed := `{"id":"f_limit","dataset":"ds_limits","object_type":"UsageLimit","creates_objects":true,"basis":"declared","attributes":[{"attribute":"name","column":"row_id"}],"identity":[` + c.key + `]}`
		_, err := sxCompile(t, mcxSource, sxMapping(feed, ""), true)
		if got := sxErrors(err); !strings.Contains(strings.Join(got, "\n"), c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// [REQ-1980]
func TestCompileScaleRefusesALinkDefinitionThatMakesTheLinkOfASecondContext(t *testing.T) {
	proj := `{"id":"f_project","dataset":"ds_limits","object_type":"Project","creates_objects":true,"basis":"declared","attributes":[{"attribute":"name","column":"project"}],"identity":[` + mcxProjectKey + `]}`
	link := `{"id":"l_applies","link_type":"APPLIES_TO","from":{"feed":"f_limit","columns":["project"]},"to":{"feed":"f_project","columns":["project"]},"condition":"same_key","basis":"declared"}`
	_, err := sxCompile(t, mcxSource, sxMapping(mcxLimitFeed(mcxLimitKey()...)+","+proj, link), true)
	want := "mapping.link.duplicates_context /links/0/link_type"
	if got := sxErrors(err); len(got) != 1 || got[0] != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

const mcxRows = "row_id,family,cluster,project,kind,amount\n" +
	"L-1,slurm,c1,PRJ-1,quota,8\n" +
	"L-2,slurm,c1,PRJ-2,quota,4\n" +
	"L-3,slurm,c2,PRJ-1,quota,2\n"

// [REQ-1980]
func TestPrepareGivesAKeyWithTwoContextsOneChainOfParentsForEachContext(t *testing.T) {
	plan := sxScalePlan(t, mcxSource, sxMapping(mcxLimitFeed(mcxLimitKey()...), ""))
	mem, _ := sxReceive(t, plan, sxTexts{"ds_limits": mcxRows, "ds_scopes": "row_id,agent,project,task\n"}, PageOptions{})
	page := mem.pages[0]
	reg := sxRegistry(t)
	scheduler, _ := reg.ObjectTypeByName("Scheduler")
	project, _ := reg.ObjectTypeByName("Project")
	var of [3][]StageParent
	for _, p := range page.Parents {
		of[p.No] = append(of[p.No], p)
	}
	for no, ps := range of {
		if len(ps) != 2 || ps[0].Branch != 0 || ps[0].Level != 1 || ps[0].TypeNo != scheduler.TypeNo || ps[1].Branch != 1 || ps[1].Level != 1 || ps[1].TypeNo != project.TypeNo {
			t.Fatalf("row %d: the scheduler is the chain of the first context and the project of the second: %+v", no, ps)
		}
	}
	// a parent that two rows share has one signature, and a parent that differs another
	if of[0][0].SigHash != of[1][0].SigHash || of[0][0].SigHash == of[2][0].SigHash || of[0][1].SigHash != of[2][1].SigHash || of[0][1].SigHash == of[1][1].SigHash {
		t.Errorf("the signatures of the parents: %+v", of)
	}
	// the key of a row is the shape of its two contexts and the kind: the parents are not in it, the database mixes them in
	keys := page.Keys
	if len(keys) != 3 || keys[0].SigHash != keys[1].SigHash || keys[0].SigHash != keys[2].SigHash || keys[0].Cand != "" || keys[0].LinkRef == "" {
		t.Errorf("the key has no id yet and the same shape for every row: %+v", keys)
	}
	if strings.Count(keys[0].Sig, "context") != 2 {
		t.Errorf("the signature names both contexts: %q", keys[0].Sig)
	}
	// the arrays of the stage: the first chain, a separator, the second chain
	types, sigs := AncestorArrays(of[0])
	if len(types) != 3 || types[0] != scheduler.TypeNo || types[1] != AncestorSeparator || types[2] != project.TypeNo || len(sigs[1]) != 0 || len(sigs[0]) != 16 || len(sigs[2]) != 16 {
		t.Errorf("the arrays of the parents: %v", types)
	}
	types, _ = AncestorArrays(of[0][:1])
	if len(types) != 1 || types[0] != scheduler.TypeNo {
		t.Errorf("a key with one context has no separator: %v", types)
	}
}

// [REQ-1980]
func TestAnObjectOfAKeyWithTwoContextsHasTheIdOfBothParentsAndTheIdsAreAskedForTogether(t *testing.T) {
	plan := sxScalePlan(t, mcxSource, sxMapping(mcxLimitFeed(mcxLimitKey()...), ""))
	reg := sxRegistry(t)
	limit, _ := reg.ObjectTypeByName("UsageLimit")
	idOf := func(parentA, parentB, kind string) string {
		a := graph.KeyPart{Kind: graph.PartContext, Ref: "lt.managed_by"}
		b := graph.KeyPart{Kind: graph.PartContext, Ref: "lt.applies_to"}
		sched, _ := reg.ObjectTypeByName("Scheduler")
		proj, _ := reg.ObjectTypeByName("Project")
		pa, err := graph.NewObjectID(sched.ID, []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.scheduler.cluster_name", Value: parentA}})
		if err != nil {
			t.Fatal(err)
		}
		pb, err := graph.NewObjectID(proj.ID, []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.project.project_code", Value: parentB}})
		if err != nil {
			t.Fatal(err)
		}
		a.Objects, b.Objects = []graph.ObjectID{pa}, []graph.ObjectID{pb}
		id, err := graph.NewObjectID(limit.ID, []graph.KeyPart{a, b, {Kind: graph.PartProperty, Ref: "pr.usage_limit.limit_kind", Value: kind}})
		if err != nil {
			t.Fatal(err)
		}
		return id.String()
	}
	if idOf("c1", "P1", "quota") == idOf("c1", "P2", "quota") || idOf("c1", "P1", "quota") == idOf("c2", "P1", "quota") || idOf("c1", "P1", "quota") != idOf("c1", "P1", "quota") {
		t.Fatal("the id of the object follows both parents")
	}
	parts := keyParts(&plan.feeds[0].keys[0], nil)
	if len(parts) != 2 || parts[0].Kind != graph.PartContext || parts[1].Kind != graph.PartContext || parts[0].Ref == parts[1].Ref {
		t.Fatalf("the context parts of the key: %+v", parts)
	}
	sched, _ := reg.ObjectTypeByName("Scheduler")
	proj, _ := reg.ObjectTypeByName("Project")
	pa, _ := graph.NewObjectID(sched.ID, []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.scheduler.cluster_name", Value: "c1"}})
	pb, _ := graph.NewObjectID(proj.ID, []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.project.project_code", Value: "P1"}})
	if err := putParents(parts, pa.String()+","+pb.String(), 2); err != nil || parts[0].Objects[0] != pa || parts[1].Objects[0] != pb {
		t.Fatalf("the parents of the contexts in the order of the key: %v %+v", err, parts)
	}
	if err := putParents(parts, "not an id,"+pb.String(), 2); err == nil {
		t.Error("an id that is no id was taken")
	}
	if err := putParents(parts, pa.String(), 2); err == nil {
		t.Error("one parent for two contexts was taken")
	}
}

// [REQ-1980]
func TestMixKeySignatureKeepsTwoKeysThatDifferInAParentApart(t *testing.T) {
	base := make([]byte, graph.KeySignatureSize)
	for i := range base {
		base[i] = byte(i)
	}
	a := graph.MixKeySignature(base, []string{"obj_one"})
	b := graph.MixKeySignature(base, []string{"obj_two"})
	c := graph.MixKeySignature(base, []string{"obj_one", "obj_two"})
	d := graph.MixKeySignature(base, []string{"obj_two", "obj_one"})
	if string(a) == string(b) || string(a) == string(c) || string(c) == string(d) || len(a) != graph.KeySignatureSize || len(c) != graph.KeySignatureSize {
		t.Fatalf("the signatures differ with the parents and their order: %x %x %x %x", a, b, c, d)
	}
	if string(graph.MixKeySignature(base, []string{"obj_one"})) != string(a) || string(graph.MixKeySignature(base, nil)) != string(base) {
		t.Fatal("the same parents give the same signature and no other context leaves it as it is")
	}
}

// mcxThreeContextRegistry is the standard model with one key made up for the test: the limit of a scheduler for a project is also scoped to a region (a third context). The
// standard model has no such key; the compile and the mix of the signature do not depend on which type has it.
func mcxThreeContextRegistry(t *testing.T) *model.Registry {
	t.Helper()
	defs, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	defs = defs.Clone()
	scoped := defs.LinkTypes[0]
	scoped.ID, _ = kernel.ParseID[model.LinkTypeKind]("lt.scoped_to")
	scoped.LinkTypeNo = 9000
	scoped.Name, scoped.Aliases, scoped.Properties, scoped.Crosswalk, scoped.Description = "SCOPED_TO", nil, nil, nil, "made up for a test"
	scoped.Bindings = []model.Binding{{ID: mcxBindingID(t, "bd.scoped_to.usage_limit.region"), From: model.Endpoint{Kind: "type", Ref: "ot.usage_limit"}, To: model.Endpoint{Kind: "type", Ref: "ot.region"}, Cardinality: "N:1"}}
	defs.LinkTypes = append(defs.LinkTypes, scoped)
	for i, ot := range defs.ObjectTypes {
		if ot.Name == "UsageLimit" {
			ctx := model.KeyComponent{Context: scoped.ID}
			key := defs.ObjectTypes[i].IdentityKeys[0]
			key.Components = append(append(append([]model.KeyComponent{}, key.Components[:2]...), ctx), key.Components[2:]...)
			defs.ObjectTypes[i].IdentityKeys = []model.IdentityKey{key}
		}
	}
	reg, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func mcxCompileWith(t *testing.T, reg *model.Registry, mapping string) (*Plan, error) {
	t.Helper()
	src, err := ParseSource(strings.NewReader(mcxSource))
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseMapping(strings.NewReader(mapping))
	if err != nil {
		t.Fatal(err)
	}
	return CompileScale(reg, src, m)
}

// A key of exactly three contexts is read, with the three parents in the order of the key and the three links of the contexts; a key of four is refused by its shape before any model is
// looked at (ADR-0262, ADR-0263).
//
// [REQ-1980]
func TestCompileScaleReadsAKeyWithThreeContextsAndRefusesFour(t *testing.T) {
	reg := mcxThreeContextRegistry(t)
	region := sxKey(sxProp("code", "project"))
	three := append(mcxLimitKey()[:2:2], sxCtx("SCOPED_TO", "Region", region), sxProp("limit_kind", "kind"))
	plan, err := mcxCompileWith(t, reg, sxMapping(mcxLimitFeed(three...), ""))
	if err != nil {
		t.Fatalf("a key of three contexts: %v", err)
	}
	ctxs := plan.feeds[0].keys[0].ctxs()
	if len(ctxs) != 3 || ctxs[2].link.Name != "SCOPED_TO" || ctxs[2].parent.Name != "Region" {
		t.Fatalf("the contexts of the key: %+v", ctxs)
	}
	if links := plan.contextLinks(); len(links) != 3 {
		t.Errorf("a link for each of the three contexts, got %d", len(links))
	}
	four := append(append([]string{}, three[:3]...), sxCtx("MANAGED_BY", "Scheduler", mcxSchedulerKey), sxProp("limit_kind", "kind"))
	_, err = mcxCompileWith(t, reg, sxMapping(mcxLimitFeed(four...), ""))
	if got := sxErrors(err); !strings.Contains(strings.Join(got, "\n"), "mapping.identity.context_component_invalid /feeds/0/identity/0/components/3") {
		t.Errorf("a key of four contexts: got %q, want the shape refused at the fourth component", got)
	}
	// the signature of three parents has the three of them in it, in order, and each can be put in another's place
	base := make([]byte, graph.KeySignatureSize)
	a := graph.MixKeySignature(base, []string{"obj_one", "obj_two"})
	if string(a) == string(graph.MixKeySignature(base, []string{"obj_two", "obj_one"})) || string(a) == string(graph.MixKeySignature(base, []string{"obj_one"})) {
		t.Errorf("the signature of three parents does not tell the order or the third parent")
	}
	if got := graph.RekeyParent(a, 3, "obj_two", "obj_nine"); string(got) != string(graph.MixKeySignature(base, []string{"obj_one", "obj_nine"})) {
		t.Errorf("the third parent is not put in another's place")
	}
}

func mcxBindingID(t *testing.T, s string) model.BindingID {
	t.Helper()
	id, err := kernel.ParseID[model.BindingKind](s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
