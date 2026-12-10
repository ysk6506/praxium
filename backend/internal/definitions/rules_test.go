package definitions

import (
	"context"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

func review(t *testing.T, r *rig, p Proposal) Proposal {
	t.Helper()
	p, err := r.svc.RequestReview(ctx, p.ID, alice)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// [REQ-128] a change of one item on both sides is a same-item conflict, listed before the merge.
func TestConflictsListTheItemBothSidesChanged(t *testing.T) {
	r := newRig(t)
	set := r.apply(0, put("k", "one", `{"v":1}`), put("k", "two", `{"v":1}`)).Set
	id := r.idOf(set, "one")
	b, _ := r.propose("edit-one", putID(id, `{"v":2}`))
	r.apply(set.No, putID(id, `{"v":3}`))
	rep, err := r.svc.Conflicts(ctx, b.ID, nil)
	if err != nil || rep.Clear() {
		t.Fatalf("want a conflict, got %+v %v", rep, err)
	}
	if c := rep.Conflicts[0]; c.Class != ConflictSameItem || c.ItemID != id {
		t.Fatalf("got %+v", c)
	}
}

// [REQ-128] two items that would hold one name are a semantic conflict, found with no item changed twice, and the merge refuses.
func TestSemanticConflictOfTwoItemsWithOneName(t *testing.T) {
	r := newRig(t)
	base := r.apply(0, put("k", "keep", `{}`)).Set
	b, p := r.propose("add-same", put("k", "same", `{"from":"branch"}`))
	r.apply(base.No, put("k", "same", `{"from":"main"}`))
	rep, err := r.svc.Conflicts(ctx, b.ID, nil)
	if err != nil || len(rep.Conflicts) != 1 || rep.Conflicts[0].Class != ConflictSemantic {
		t.Fatalf("got %+v %v", rep, err)
	}
	p = r.approve(p)
	_, err = r.svc.Merge(ctx, MergeInput{ProposalID: p.ID, Actor: bob})
	if _, ok := isErr[*ConflictError](err); !ok {
		t.Fatalf("want a ConflictError, got %v", err)
	}
	wantCode(t, err, kernel.CodeConflict)
}

// [REQ-128] what the merged set fails is a result conflict, listed as such.
func TestResultConflictComesFromTheCheck(t *testing.T) {
	r := newRig(t)
	r.apply(0, put("k", "keep", `{}`))
	b, _ := r.propose("bad", put("k", "bad", `{}`))
	check := func(context.Context, []ResolvedItem) []Problem { return []Problem{{Code: "broken", Message: "no"}} }
	rep, err := r.svc.Conflicts(ctx, b.ID, check)
	if err != nil || len(rep.Conflicts) != 1 || rep.Conflicts[0].Class != ConflictResult {
		t.Fatalf("got %+v %v", rep, err)
	}
}

// [REQ-218] only a person approves; an agent does not, and neither does the one the agent acted for.
func TestOnlyAPersonApprovesAndNotTheDelegator(t *testing.T) {
	r := newRig(t)
	agent := Actor{ID: "agent-1", Kind: ActorAgent, RunID: "run-7", OnBehalfOf: "alice"}
	b, p, err := r.svc.CreateBranch(ctx, CreateBranchInput{Name: "by-agent", Actor: agent})
	if err != nil {
		t.Fatal(err)
	}
	if b, p, err = r.svc.EditBranch(ctx, EditBranchInput{BranchID: b.ID, ExpectVersion: b.Version, Changes: []Change{put("k", "n", `{}`)}, Actor: agent}); err != nil {
		t.Fatal(err)
	}
	if got := b.Authors[0]; got.RunID != "run-7" || got.OnBehalfOf != "alice" {
		t.Fatalf("the run and the delegator are kept, got %+v", got)
	}
	p, err = r.svc.RequestReview(ctx, p.ID, agent)
	if err != nil {
		t.Fatal(err)
	}
	approve := func(a Actor, pol Policy) error {
		_, err := r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: a, Policy: pol})
		return err
	}
	for _, c := range []struct {
		who    Actor
		reason string
	}{{Actor{ID: "agent-2", Kind: ActorAgent}, RefusedNotPerson}, {alice, RefusedSelf}} {
		err := approve(c.who, Policy{})
		if ae, ok := isErr[*ApprovalError](err); !ok || ae.Reason != c.reason {
			t.Fatalf("%s: got %v", c.who.ID, err)
		}
	}
	if err := approve(alice, Policy{SoloApproval: true}); err != nil {
		t.Fatalf("a solo policy lets the delegator approve: %v", err)
	}
}

// [REQ-236] a solo approval is marked in the record the audit reads.
func TestSoloApprovalIsMarked(t *testing.T) {
	r := newRig(t)
	_, p := r.propose("solo", put("k", "n", `{}`))
	p = review(t, r, p)
	p, err := r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: alice, Policy: Policy{SoloApproval: true}})
	if err != nil || !p.Approvals[0].Solo {
		t.Fatalf("got %+v %v", p.Approvals, err)
	}
}

func belongsByKind(e BranchEntry) Belonging {
	if e.Kind == "overlay" {
		return Belonging{OrgStandard: true, Scopes: []ScopeRef{{"type", e.Name}}}
	}
	return Belonging{Scopes: []ScopeRef{{"source", e.Name}}}
}

// [REQ-163] [REQ-107] [REQ-221] the approver must hold the scope of every changed item, and the organization standard needs its own role.
func TestApproverNeedsTheScopeAndTheStandardRole(t *testing.T) {
	r := newRig(t)
	_, p := r.propose("two", put("source", "s1", `{}`), put("overlay", "server", `{}`))
	p = review(t, r, p)
	try := func(pol Policy) error {
		pol.Belongs = belongsByKind
		_, err := r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: bob, Policy: pol})
		return err
	}
	if ae, ok := isErr[*ApprovalError](try(Policy{ApproverScopes: []ScopeRef{{"source", "s1"}}})); !ok || ae.Reason != RefusedOrgStandard {
		t.Fatal("an approver without the standard role is refused")
	}
	if ae, ok := isErr[*ApprovalError](try(Policy{HoldsOrgStandard: true, ApproverScopes: []ScopeRef{{"type", "server"}}})); !ok || ae.Reason != RefusedOutOfScope || len(ae.Items) != 1 {
		t.Fatalf("an approver outside the source is refused: %v", ae)
	}
	if err := try(Policy{HoldsOrgStandard: true, ApproverScopes: []ScopeRef{{"type", "server"}, {"source", "s1"}}}); err != nil {
		t.Fatalf("one approver that covers everything approves once: %v", err)
	}
}

func (r *rig) twoSets() (Set, Set, string) {
	first := r.apply(0, put("k", "a", `{"v":1}`)).Set
	id := r.idOf(first, "a")
	return first, r.apply(first.No, putID(id, `{"v":2}`)).Set, id
}

// [REQ-129] a revert that breaks something in use is refused with the findings; a dry run only shows them.
func TestRevertIsBlockedByWhatItBreaksUnlessEmergency(t *testing.T) {
	r := newRig(t)
	first, _, id := r.twoSets()
	impact := func(_ context.Context, _ []ResolvedItem, entries []BranchEntry) []Impact {
		return []Impact{{ItemID: entries[0].ItemID, Code: "in_use", Message: "item " + id + " is used by a source"}}
	}
	in := RevertInput{RestoreInput: RestoreInput{SetNo: first.No, Actor: alice}, Impact: impact}
	dry := in
	dry.DryRun = true
	if res, err := r.svc.Revert(ctx, dry); err != nil || len(res.Impacts) != 1 || res.Branch.ID != "" {
		t.Fatalf("a dry run shows the impact and opens nothing: %+v %v", res, err)
	}
	res, err := r.svc.Revert(ctx, in)
	if blocked, ok := isErr[*ImpactBlockedError](err); !ok || len(blocked.Impacts) != 1 || res.Branch.ID != "" {
		t.Fatalf("want a blocked revert, got %v", err)
	}
	if open, _ := r.svc.Branches(ctx, BranchOpen); len(open) != 0 {
		t.Fatal("a blocked revert opens no branch")
	}
	in.Emergency = "the new field floods the pipeline"
	res, err = r.svc.Revert(ctx, in)
	if err != nil || res.Proposal.Emergency != in.Emergency || res.Branch.Origin != OriginRestore {
		t.Fatalf("an emergency revert goes ahead as a new proposal: %+v %v", res, err)
	}
	p := review(t, r, res.Proposal)
	p, err = r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: alice, Policy: Policy{EmergencyApprover: true}})
	if err != nil || !p.Approvals[0].Emergency {
		t.Fatalf("the admin approves the emergency revert: %+v %v", p.Approvals, err)
	}
	merged, err := r.svc.Merge(ctx, MergeInput{ProposalID: p.ID, Actor: alice})
	if err != nil || merged.Set.No != 3 {
		t.Fatalf("the revert makes a new set after the head: %+v %v", merged, err)
	}
}

// [REQ-173] an item that lets an attribute be less sensitive than its column is approved by the admin alone.
func TestLoweringASensitivityNeedsTheAdmin(t *testing.T) {
	r := newRig(t)
	_, p := r.propose("lower", put("mapping", "m1", `{}`))
	p = review(t, r, p)
	belongs := func(BranchEntry) Belonging { return Belonging{LowersSensitivity: true} }
	_, err := r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: bob, Policy: Policy{Belongs: belongs, HoldsOrgStandard: true}})
	if ae, ok := isErr[*ApprovalError](err); !ok || ae.Reason != RefusedSensitivity || len(ae.Items) != 1 {
		t.Fatalf("an approver who is not the admin is refused: %v", err)
	}
	if _, err := r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: bob, Policy: Policy{Belongs: belongs, SensitivityApprover: true}}); err != nil {
		t.Fatalf("the admin approves: %v", err)
	}
}

// [REQ-163] [ADR-0208] an item that belongs to the whole scope alone (a saved query that reads no type) is refused to an approver of a part, and the refusal says why;
// an approver of the whole scope approves it. A removal entry keeps the kind and the name of the item it removes.
func TestWholeScopeOnlyItemsAreRefusedToAScopedApprover(t *testing.T) {
	r := newRig(t)
	_, p := r.propose("q", put("saved_query", "q1", `{}`))
	p = review(t, r, p)
	belongs := func(BranchEntry) Belonging { return Belonging{WholeScopeOnly: true} }
	_, err := r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: bob, Policy: Policy{Belongs: belongs, ApproverScopes: []ScopeRef{{"type", "Rack"}}}})
	if ae, ok := isErr[*ApprovalError](err); !ok || ae.Reason != RefusedOutOfScope || !strings.Contains(ae.Error(), "whole scope") {
		t.Fatalf("a scoped approver: %v", err)
	}
	if _, err := r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: bob, Policy: Policy{Belongs: belongs}}); err != nil {
		t.Fatalf("an approver of the whole scope: %v", err)
	}
}

// [REQ-163] [ADR-0208] the entry of a removal keeps the kind and the name of the item, so that the grade and the scope of the change know what it removes.
func TestARemovalEntryKeepsTheKindAndTheNameOfTheItem(t *testing.T) {
	r := newRig(t)
	set := r.apply(0, put("saved_query", "q1", `{"a":1}`)).Set
	id := r.idOf(set, "q1")
	b, _ := r.propose("drop", Change{ItemID: id, Remove: true})
	got, err := r.svc.Branch(ctx, b.ID)
	if err != nil || len(got.Entries) != 1 || got.Entries[0].Op != OpRemove || got.Entries[0].Kind != "saved_query" || got.Entries[0].Name != "q1" {
		t.Fatalf("the entry: %+v %v", got.Entries, err)
	}
}
