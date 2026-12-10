package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

// msrApproval makes the head of a folder with two sources and the mapping of the first, and a proposal in review that makes the mapping read a dataset of the
// second source as well (the feed names it <source id>.<dataset id>, ADR-0205). It approves the proposal with the scope given and gives what that says.
func msrApproval(t *testing.T, feed string, scopes ...definitions.ScopeRef) error {
	t.Helper()
	s, dir, d := diDesk(t)
	ctx := context.Background()
	in := httpapi.ItemsInput{Message: "two sources", Items: []httpapi.ItemInput{
		{Kind: "source", Name: "src_a", Body: diBody(impSource("src_a", "ds_a"))},
		{Kind: "source", Name: "src_b", Body: diBody(impSource("src_b", "ds_b"))},
		{Kind: "mapping", Name: "m_a", Body: diBody(impMapping("m_a", impFeed("f_a", "ds_a")))},
	}}
	if _, err := s.Apply(ctx, in, diBoth); err != nil {
		t.Fatal(err)
	}
	ch, release, err := (changesDesk{dir: dir, d: d.deps}).Open(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	head, _, err := ch.Svc.Head(ctx)
	if err != nil {
		t.Fatal(err)
	}
	items, err := ch.Svc.SetItems(ctx, head.No)
	if err != nil {
		t.Fatal(err)
	}
	var mapping definitions.ResolvedItem
	for _, it := range items {
		if it.Name == "m_a" {
			mapping = it
		}
	}
	alice, bob := definitions.Actor{ID: "alice"}, definitions.Actor{ID: "bob"}
	b, _, err := ch.Svc.CreateBranch(ctx, definitions.CreateBranchInput{Name: "read-b", Actor: alice})
	if err != nil {
		t.Fatal(err)
	}
	body := json.RawMessage(diBody(impMapping("m_a", impFeed("f_a", "ds_a"), feed)))
	_, p, err := ch.Svc.EditBranch(ctx, definitions.EditBranchInput{BranchID: b.ID, ExpectVersion: b.Version, Actor: alice,
		Changes: []definitions.Change{{ItemID: mapping.ItemID, SchemaVersion: mapping.SchemaVersion, Body: body}}})
	if err != nil {
		t.Fatal(err)
	}
	if p, err = ch.Svc.RequestReview(ctx, p.ID, alice); err != nil {
		t.Fatal(err)
	}
	_, err = ch.Svc.Approve(ctx, definitions.ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: bob, Policy: definitions.Policy{Belongs: ch.Belongs, ApproverScopes: scopes}})
	return err
}

// [REQ-221] [REQ-478] An approver of the source src_a (and of the mapping) does not approve alone a mapping that reads a dataset of the source src_b as
// <source id>.<dataset id>: the mapping belongs to every source it reads, so the approver of both does.
func TestMsrAScopedApproverDoesNotApproveAMappingThatReadsAnotherSource(t *testing.T) {
	a := []definitions.ScopeRef{{Kind: "mapping", ID: "m_a"}, {Kind: "source", ID: "src_a"}}
	err := msrApproval(t, impFeed("f_b", "src_b.ds_b"), a...)
	var ae *definitions.ApprovalError
	if !errors.As(err, &ae) || ae.Reason != definitions.RefusedOutOfScope || len(ae.Items) != 1 {
		t.Fatalf("the approver of the source src_a approved a mapping that reads src_b: %v", err)
	}
	both := append(append([]definitions.ScopeRef(nil), a...), definitions.ScopeRef{Kind: "source", ID: "src_b"})
	if err := msrApproval(t, impFeed("f_b", "src_b.ds_b"), both...); err != nil {
		t.Fatalf("the approver of both sources: %v", err)
	}
}

// [REQ-221] [REQ-478] The same holds for the input of a refinement and the other input of a join, which name datasets of another source too.
func TestMsrTheInputsOfARefinementNameTheSourcesTheMappingReads(t *testing.T) {
	bel := withReadSources(definitions.Belonging{}, definitions.BranchEntry{Kind: "mapping", Name: "m_x", Body: []byte(`{"version":1,"id":"m_x","feeds":[],"refinements":[` +
		`{"id":"r1","input":"src_b.ds_b","ops":[{"op":"join","with":"src_c.ds_c"}]},{"id":"r2","input":"r1","ops":[{"op":"union","inputs":["src_d.ds_d","ds_a"]}]}]}`)},
		map[string][]string{"ds_a": {"src_a"}})
	got := map[string]bool{}
	for _, sc := range bel.Scopes {
		got[sc.Kind+":"+sc.ID] = true
	}
	for _, want := range []string{"source:src_b", "source:src_c", "source:src_d", "source:src_a"} {
		if !got[want] {
			t.Errorf("the scopes %v do not hold %s", bel.Scopes, want)
		}
	}
}
