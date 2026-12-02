package ingest

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The links the contexts declare, as the computation of the links reads them (ADR-0138). Every helper starts with rcx.

// rcxMapping has a link definition (a rack, keyed by its tag, in the room its row names), feeds whose keys have a context of LOCATED_IN at
// three depths, and a feed whose two keys both have a context of PART_OF, which reads the rows whose tag is T1 (it holds the others).
func rcxMapping() string {
	plane := `{"id":"f_plane","dataset":"r_t1","object_type":"ControlPlane","creates_objects":true,"basis":"observed","attributes":[{"attribute":"name","column":"rack"}],
  "identity":[` + sxWithPriority(sxKey(sxCtx("PART_OF", "ContainerCluster", `{"scheme":"k8s_cluster_uid","column":"site"}`), sxProp("name", "rack")), 1) + `,` +
		sxWithPriority(sxKey(sxCtx("PART_OF", "ContainerCluster", `{"scheme":"k8s_cluster_uid","column":"building"}`)), 2) + `]}`
	feeds := strings.Join([]string{sxFeedOf("f_site", "Site", sxSiteKey()), sxFeedOf("f_building", "Building", sxBuildingKey()),
		sxFeedOf("f_floor", "Floor", sxFloorKey()), sxFeedOf("f_room", "Room", sxRoomKey()), sxFeedOf("f_rack", "Rack", sxKey(sxProp("asset_tag", "tag"))), plane}, ",")
	link := `{"id":"l_in","link_type":"LOCATED_IN","from":{"feed":"f_rack","columns":["room"]},"to":{"feed":"f_room","columns":["room"]},"condition":"same_key","basis":"declared"}`
	return `{"refinements":[{"id":"r_t1","input":"ds_places","ops":[{"op":"filter","column":"tag","in":["T1"]}]}],` + strings.TrimPrefix(sxMapping(feeds, link), "{")
}

// [REQ-735]
func TestRcxTheContextsOfAFeedAreOneDefinitionForEachLinkTypeAfterTheLinkDefinitionsAndTheStartSaysThem(t *testing.T) {
	plan := sxScalePlan(t, sxPlacesSource, rcxMapping())
	defs := RecomputeLinkDefsOf(map[int64]*Plan{3: plan})
	got := RecomputeLinksStart{Defs: defs}.DefsText()
	// the link definition is 0 (f_rack is feed 4, f_room feed 3); the contexts of f_building (1), f_floor (2), f_room (3) and the two keys
	// of f_plane (5) follow, with no To side
	if want := "3/0=4>3;3/1=1<0;3/2=2<0;3/3=3<0;3/4=5<0,1;"; got != want {
		t.Errorf("the definitions are %q, want %q", got, want)
	}
	start := RecomputeLinksStart{Defs: defs}
	if err := start.Validate(); err != nil || !start.HasContext() || (RecomputeLinksStart{Defs: defs[:1]}).HasContext() {
		t.Errorf("the start: %v, %v", err, start.HasContext())
	}
	for _, bad := range []RecomputeLinkDef{{SrcNo: 1, Def: 0, Context: true}, {SrcNo: 1, Def: 0, Keys: []int{0}}} {
		if (RecomputeLinksStart{Defs: []RecomputeLinkDef{bad}}).Validate() == nil {
			t.Errorf("a definition that is a context's without keys or has keys without a context is accepted: %+v", bad)
		}
	}
	if d := defs[4]; !d.Context || d.ToFeed != -1 || d.FromFeed != 5 || len(d.Keys) != 2 {
		t.Errorf("the definition of the plane: %+v", d)
	}
}

// rcxEnd is the end of the record of a place (cells of ds_places) for the definition given; a held record has the tag T2, which the feed
// of the planes holds.
func rcxEnd(t *testing.T, def, targets int, held bool) RecomputeEnd {
	t.Helper()
	ids := kernel.NewSequentialIDs()
	from, _ := kernel.NewID[graph.ObjectKind](ids, "obj")
	to, _ := kernel.NewID[graph.ObjectKind](ids, "obj")
	tag := "T1"
	if held {
		tag = "T2"
	}
	e := RecomputeEnd{Rid: 9, SrcNo: 3, DatasetNo: 1, Dataset: "ds_places", Key: "r1", Fields: []string{"r1", "HQ", "B1", "F1", "R1", "rack a", tag},
		Def: def, Held: held, FromObj: 21, FromRef: from.String(), Targets: targets}
	if targets > 0 {
		e.ToObj, e.ToRef = 22, to.String()
	}
	return e
}

// [REQ-735]
func TestRcxTheEndOfAContextMakesTheLinkToTheParentItIsGivenWithTheBasisAndTheGradeOfTheFeedAndNoAttributes(t *testing.T) {
	plan := sxScalePlan(t, sxPlacesSource, rcxMapping())
	c := NewLinkComputer(map[int64]*Plan{3: plan}, graph.NewContentHasher(sxRegistry(t), graph.NewTestKeyProvider("rcx"), graph.KGID{}))
	page := func(es ...RecomputeEnd) RecomputedLinksPage {
		t.Helper()
		out, err := c.MakeLinks(RecomputeLinksPage{Unit: 1, Phase: LinksPhaseFrom, Last: true, Ends: es})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := page(rcxEnd(t, 1, 1, false))
	if len(got.Candidates) != 1 || len(got.Results) != 1 || len(got.Problems) != 0 || got.Results[0].Ref != got.Candidates[0].Row.Ref {
		t.Fatalf("the end of a building: %+v", got)
	}
	cand := got.Candidates[0]
	if cand.Who.LinkName != "LOCATED_IN" || cand.Who.DefID != "f_building" || cand.Who.Shown != "{no attributes}" || cand.Row.Basis != "declared" || cand.Row.Grade == "" ||
		cand.Row.Src != 21 || cand.Row.Dst != 22 || cand.Row.Def != 1 || !strings.Contains(string(cand.Row.SourceRefs), "src_places/ds_places/r1") {
		t.Errorf("the link of a context: %+v %+v", cand.Row, cand.Who)
	}
	if string(cand.Row.Doc) != "{}" {
		t.Errorf("the link of a context has attributes: %s", cand.Row.Doc)
	}
	// keys that gave two parents say so, but not for a row a rule filtered out; a parent no table knows makes no link and says nothing
	two := page(rcxEnd(t, 4, 2, false))
	if len(two.Candidates) != 0 || len(two.Results) != 1 || len(two.Problems) != 1 || two.Problems[0].Kind != ProblemLinkAmbiguous || two.Problems[0].Feed != 4 ||
		!strings.Contains(two.Problems[0].Reason, "f_plane") {
		t.Errorf("two parents: %+v", two)
	}
	if held := page(rcxEnd(t, 4, 2, true)); len(held.Problems) != 0 || len(held.Results) != 1 || len(held.Candidates) != 0 {
		t.Errorf("two parents of a row a rule filtered out: %+v", held)
	}
	if none := page(rcxEnd(t, 2, 0, false)); len(none.Problems) != 0 || len(none.Results) != 1 || none.Results[0].Ref != "" || len(none.Candidates) != 0 {
		t.Errorf("a parent no table knows: %+v", none)
	}
	// a definition the plan does not have, and cells of another declaration, make nothing
	bad := rcxEnd(t, 1, 1, false)
	bad.Fields = bad.Fields[:3]
	if out := page(rcxEnd(t, 9, 1, false), bad); out.Skipped != 2 || len(out.Results) != 0 {
		t.Errorf("ends that make nothing: %+v", out)
	}
	// an end to an id that is not one is an error
	broken := rcxEnd(t, 1, 1, false)
	broken.ToRef = "not an id"
	if _, err := c.MakeLinks(RecomputeLinksPage{Phase: LinksPhaseFrom, Ends: []RecomputeEnd{broken}}); err == nil {
		t.Error("an end to a bad object makes a link")
	}
}
