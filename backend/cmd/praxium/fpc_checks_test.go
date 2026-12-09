package main

import (
	"context"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// fpcHead stores a source and a mapping as the head of a folder and gives the desk of the routes that change the definitions on it.
func fpcHead(t *testing.T) (changesDesk, definitions.ResolvedItem, definitions.ResolvedItem) {
	t.Helper()
	s, dir, d := diDesk(t)
	ctx := context.Background()
	saved, err := s.Apply(ctx, diNew(impSource("src_a", "ds_a"), impMapping("m_a", impFeed("f_a", "ds_a"))), diBoth)
	if err != nil {
		t.Fatal(err)
	}
	desk := changesDesk{dir: dir, d: d.deps}
	ch, release, err := desk.Open(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	head, _, err := ch.Svc.Head(ctx)
	if err != nil {
		t.Fatal(err)
	}
	items, err := ch.Svc.SetItems(ctx, head.No)
	if err != nil || len(items) != 2 {
		t.Fatalf("items: %v %v", items, err)
	}
	var src, mp definitions.ResolvedItem
	for _, it := range items {
		if it.ItemID == saved.Items[0].ItemID {
			src = it
		} else {
			mp = it
		}
	}
	return desk, src, mp
}

func fpcModify(it definitions.ResolvedItem, body string) definitions.BranchEntry {
	return definitions.BranchEntry{ItemID: it.ItemID, Op: definitions.OpModify, Kind: it.Kind, Name: it.Name, SchemaVersion: it.SchemaVersion, Body: []byte(body), BaseHash: it.ContentHash}
}

// [REQ-220] The grade of a change comes from the change and the lineage of the head: tests alone are R0, a feed's attributes R2, its identity rule R3,
// a new connection R3, and what a change reaches among the definitions is told.
func TestFpcRiskIsComputedFromTheChangeAndTheLineage(t *testing.T) {
	desk, src, mp := fpcHead(t)
	ctx := context.Background()
	ch, release, err := desk.Open(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	grade := func(e definitions.BranchEntry) proposalcheck.Risk {
		r, err := ch.Assess(ctx, []definitions.BranchEntry{e})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	withTests := strings.Replace(string(mp.Body), `"feeds"`, `"tests":{"one":{"input":{"ds_a":[{"asset_id":"a-1","serial_number":"s-1","manufacturer":"acme"}]},"expect":{"objects":[{"object_type":"PhysicalServer","count":1}]}}},"feeds"`, 1)
	if r := grade(fpcModify(mp, withTests)); r.Grade != proposalcheck.R0 || r.KGEffect {
		t.Errorf("tests alone change no result: %+v", r)
	}
	moreAttr := strings.Replace(string(mp.Body), `"attributes":[`, `"attributes":[{"attribute":"model","column":"asset_id"},`, 1)
	r := grade(fpcModify(mp, moreAttr))
	if r.Grade != proposalcheck.R2 || !r.KGEffect || len(r.Types) == 0 || r.Types[0] != "PhysicalServer" || r.Need.Count != 1 {
		t.Errorf("an attribute of a feed is R2 and reaches its type: %+v", r)
	}
	otherIdentity := strings.Replace(string(mp.Body), `"priority":1`, `"priority":2`, 1)
	if r := grade(fpcModify(mp, otherIdentity)); r.Grade != proposalcheck.R3 || r.Floor != proposalcheck.R3 || r.Need.Count != 2 || len(r.Need.Roles) != 1 || r.Need.Roles[0] != "admin" {
		t.Errorf("an identity rule is R3 and asks two approvals with an admin: %+v", r)
	}
	// a source that is only renamed is R0; one that gets a connection is R3 whatever the KG says
	renamed := strings.Replace(string(src.Body), `"adapter":"file"`, `"name":"A source","adapter":"file"`, 1)
	if r := grade(fpcModify(src, renamed)); r.Grade != proposalcheck.R0 {
		t.Errorf("a name is R0: %+v", r)
	}
	remote := strings.Replace(string(src.Body), `"adapter":"file"`, `"adapter":"file","connection":{"base_url":"https://example.test/api"}`, 1)
	if r := grade(fpcModify(src, remote)); r.Grade != proposalcheck.R3 {
		t.Errorf("a connection is R3: %+v", r)
	}
	if r := grade(definitions.BranchEntry{ItemID: mp.ItemID, Op: definitions.OpRemove, Kind: mp.Kind, Name: mp.Name}); r.Grade != proposalcheck.R3 {
		t.Errorf("a removed mapping is R3: %+v", r)
	}
}

// [REQ-171] A merge runs the sample tests of the mappings: a test that holds passes, one that does not stops the merge with a problem that names it.
func TestFpcMergeRunsTheSampleTestsOfTheMappings(t *testing.T) {
	desk, _, mp := fpcHead(t)
	ctx := context.Background()
	ch, release, err := desk.Open(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	head, _, _ := ch.Svc.Head(ctx)
	items, _ := ch.Svc.SetItems(ctx, head.No)
	rows := `[{"asset_id":"a-1","serial_number":"s-1","manufacturer":"acme"},{"asset_id":"a-2","serial_number":"s-2","manufacturer":"acme"},{"asset_id":"a-3","manufacturer":"acme"}]`
	with := func(expect string) []definitions.ResolvedItem {
		body := strings.Replace(string(mp.Body), `"feeds"`, `"tests":{"two_servers":{"input":{"ds_a":`+rows+`},"expect":`+expect+`}},"feeds"`, 1)
		out := append([]definitions.ResolvedItem(nil), items...)
		for i := range out {
			if out[i].ItemID == mp.ItemID {
				out[i].Body = []byte(body)
			}
		}
		return out
	}
	if ps := ch.Check(ctx, with(`{"objects":[{"object_type":"PhysicalServer","count":2}],"problems":["missing_identity"],"absent":[{"link_type":"hosts"}]}`)); len(ps) != 0 {
		t.Fatalf("the test holds: %+v", ps)
	}
	ps := ch.Check(ctx, with(`{"objects":[{"object_type":"PhysicalServer","count":3}]}`))
	if len(ps) != 1 || ps[0].Code != "item_test_failed" || ps[0].ItemID != mp.ItemID || !strings.Contains(ps[0].Message, "two_servers") {
		t.Fatalf("a test that fails stops the merge and says which: %+v", ps)
	}
}

// [REQ-221] A mapping belongs to the sources of the datasets it reads, so the approver of it holds their scope.
func TestFpcAMappingBelongsToTheSourcesItReads(t *testing.T) {
	desk, _, mp := fpcHead(t)
	ctx := context.Background()
	ch, release, err := desk.Open(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	bel := ch.Belongs(definitions.BranchEntry{ItemID: mp.ItemID, Op: definitions.OpModify, Kind: mp.Kind, Name: mp.Name, Body: mp.Body})
	want := map[definitions.ScopeRef]bool{{Kind: "mapping", ID: "m_a"}: true, {Kind: "source", ID: "src_a"}: true}
	if len(bel.Scopes) != 2 || !want[bel.Scopes[0]] || !want[bel.Scopes[1]] {
		t.Fatalf("scopes: %+v", bel.Scopes)
	}
}
