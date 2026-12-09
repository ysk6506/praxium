package definitions

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

func carol() Actor { return Actor{ID: "carol"} }

func two(t *testing.T, r *rig) Proposal {
	t.Helper()
	r.apply(0, put("k", "keep", `{}`))
	_, p := r.propose("two", put("k", "x", `{"v":1}`))
	p, err := r.svc.RequestReview(ctx, p.ID, alice)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// [REQ-220] A grade that asks for two approvals, one of them with a role, keeps the proposal in review until both are given.
func TestApprovalNeedHoldsTheProposalInReviewUntilMet(t *testing.T) {
	r := newRig(t)
	p := two(t, r)
	need := ApprovalNeed{Count: 2, Roles: []string{"admin"}}
	first, err := r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: bob, Policy: Policy{Need: need, Roles: []string{"approver"}}})
	if err != nil || first.State != ProposalInReview || len(first.Approvals) != 1 {
		t.Fatalf("one approval does not do: %+v %v", first, err)
	}
	if _, err := r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: bob, Policy: Policy{Need: need}}); err == nil {
		t.Fatal("the same person approves once")
	} else if ae, ok := isErr[*ApprovalError](err); !ok || ae.Reason != RefusedDuplicate {
		t.Fatalf("want a duplicate refusal, got %v", err)
	}
	second, err := r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: carol(), Policy: Policy{Need: need, Roles: []string{"approver"}}})
	if err != nil || second.State != ProposalInReview {
		t.Fatalf("two approvals without the role do not do: %+v %v", second, err)
	}
	// a third person with the role completes it
	third, err := r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: Actor{ID: "dave"}, Policy: Policy{Need: need, Roles: []string{"admin"}}})
	if err != nil || third.State != ProposalApproved {
		t.Fatalf("want approved, got %+v %v", third, err)
	}
}

// [REQ-220] The merge asks for the approvals again with the need of the risk it is computed with at the merge.
func TestMergeRefusesApprovalsThatAreFewerThanTheNeed(t *testing.T) {
	r := newRig(t)
	p := two(t, r)
	p, err := r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: bob})
	if err != nil || p.State != ProposalApproved {
		t.Fatal(err)
	}
	_, err = r.svc.Merge(ctx, MergeInput{ProposalID: p.ID, Actor: bob, Need: &ApprovalNeed{Count: 2}})
	if ae, ok := isErr[*ApprovalError](err); !ok || ae.Reason != RefusedNeed {
		t.Fatalf("want approvals_missing, got %v", err)
	}
	if _, err := r.svc.Merge(ctx, MergeInput{ProposalID: p.ID, Actor: bob, Need: &ApprovalNeed{Count: 1}}); err != nil {
		t.Fatal(err)
	}
}

// [REQ-219] The reason is written in a draft or in review, voids approvals when it changes, and is refused once the proposal is approved or merged.
func TestRationaleIsRecordedAndVoidsApprovalsWhenItChanges(t *testing.T) {
	r := newRig(t)
	p := two(t, r)
	zero := 0
	rat := Rationale{TriggerRef: "PROB-1", Evidence: []Evidence{{KGVersion: "K-1", Query: "q"}}, Intent: &Intent{KGEffect: KGEffectChange, Modifies: &zero}, Alternatives: []Alternative{{Option: "do nothing", WhyNot: "it stays broken"}}}
	p, err := r.svc.SetRationale(ctx, SetRationaleInput{ProposalID: p.ID, Rationale: rat, Actor: alice})
	if err != nil || p.Rationale == nil || p.Rationale.TriggerRef != "PROB-1" {
		t.Fatalf("got %+v %v", p, err)
	}
	if p.ContentHash == "" {
		t.Fatal("the reason does not touch the content hash")
	}
	need := ApprovalNeed{Count: 2}
	p, _ = r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: bob, Policy: Policy{Need: need}})
	same, err := r.svc.SetRationale(ctx, SetRationaleInput{ProposalID: p.ID, Rationale: rat, Actor: alice})
	if err != nil || len(same.Approvals) != 1 {
		t.Fatalf("the same reason keeps the approvals: %+v %v", same, err)
	}
	rat.TriggerRef = "PROB-2"
	changed, err := r.svc.SetRationale(ctx, SetRationaleInput{ProposalID: p.ID, Rationale: rat, Actor: alice})
	if err != nil || len(changed.Approvals) != 0 || changed.State != ProposalInReview {
		t.Fatalf("another reason voids the approvals: %+v %v", changed, err)
	}
	changed, _ = r.svc.Approve(ctx, ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: bob})
	if _, err := r.svc.SetRationale(ctx, SetRationaleInput{ProposalID: p.ID, Rationale: rat, Actor: alice}); kernel.CodeOf(err) != kernel.CodeConflict {
		t.Fatalf("an approved proposal keeps its reason: %v", err)
	}
	_ = changed
}

// [REQ-219] A reason that does not hold together is refused.
func TestRationaleIsChecked(t *testing.T) {
	r := newRig(t)
	p := two(t, r)
	neg := -1
	for name, rat := range map[string]Rationale{
		"effect":      {Intent: &Intent{KGEffect: "maybe"}},
		"count":       {Intent: &Intent{Adds: &neg}},
		"evidence":    {Evidence: []Evidence{{}}},
		"alternative": {Alternatives: []Alternative{{WhyNot: "x"}}},
	} {
		if _, err := r.svc.SetRationale(ctx, SetRationaleInput{ProposalID: p.ID, Rationale: rat, Actor: alice}); kernel.CodeOf(err) != kernel.CodeInvalidValue {
			t.Errorf("%s: want invalid_value, got %v", name, err)
		}
	}
}

// [REQ-221] One principal has its own room: open branches, proposals that wait and proposals of a day.
func TestLimitsOfOnePrincipal(t *testing.T) {
	r := newRig(t, Limits{MaxOpenBranchesPerActor: 2, MaxPendingPerActor: 1, MaxProposalsPerActorPerDay: 3})
	open := func(a Actor) error {
		_, _, err := r.svc.CreateBranch(ctx, CreateBranchInput{Name: "b", Actor: a})
		return err
	}
	if err := open(alice); err != nil {
		t.Fatal(err)
	}
	if err := open(alice); err != nil {
		t.Fatal(err)
	}
	var le *LimitError
	if err := open(alice); !asLimit(err, &le) || le.Limit != "max_open_branches_per_actor" {
		t.Fatalf("want the limit of open branches, got %v", err)
	}
	if err := open(bob); err != nil {
		t.Fatalf("another principal has its own room: %v", err)
	}
	// pending: one proposal in review, the second does not go to review
	r2 := newRig(t, Limits{MaxPendingPerActor: 1})
	r2.apply(0, put("k", "keep", `{}`))
	_, p1 := r2.propose("one", put("k", "a", `{}`))
	_, p2 := r2.propose("two", put("k", "b", `{}`))
	if _, err := r2.svc.RequestReview(ctx, p1.ID, alice); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.svc.RequestReview(ctx, p2.ID, alice); !asLimit(err, &le) || le.Limit != "max_pending_per_actor" {
		t.Fatalf("want the limit of waiting proposals, got %v", err)
	}
	// per day: the third proposal of a day passes, the fourth does not, and the day after it does
	r3 := newRig(t, Limits{MaxProposalsPerActorPerDay: 3})
	for i := 0; i < 3; i++ {
		if err := func() error {
			_, _, err := r3.svc.CreateBranch(ctx, CreateBranchInput{Name: "d", Actor: alice})
			return err
		}(); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := r3.svc.CreateBranch(ctx, CreateBranchInput{Name: "d", Actor: alice}); !asLimit(err, &le) || le.Limit != "max_proposals_per_actor_per_day" {
		t.Fatalf("want the limit of a day, got %v", err)
	}
	r3.clock.Advance(25 * time.Hour)
	if _, _, err := r3.svc.CreateBranch(ctx, CreateBranchInput{Name: "d", Actor: alice}); err != nil {
		t.Fatalf("a day later: %v", err)
	}
}

func asLimit(err error, into **LimitError) bool {
	l, ok := isErr[*LimitError](err)
	*into = l
	return ok
}

// [REQ-221] The merge queue lists the approved proposals by the time of their approval and says which one waits for which.
func TestMergeQueueOrdersApprovedProposalsAndNamesWhatTheyWaitFor(t *testing.T) {
	r := newRig(t)
	set := r.apply(0, put("k", "one", `{"v":1}`), put("k", "two", `{"v":1}`)).Set
	idOne := r.idOf(set, "one")
	_, p1 := r.propose("edit-one", putID(idOne, `{"v":2}`))
	_, p2 := r.propose("edit-one-too", putID(idOne, `{"v":3}`))
	_, p3 := r.propose("add", put("k", "three", `{}`))
	p2 = r.approve(p2)
	r.clock.Advance(time.Minute)
	p1 = r.approve(p1)
	r.clock.Advance(time.Minute)
	p3 = r.approve(p3)
	q, err := r.svc.MergeQueue(ctx)
	if err != nil || len(q) != 3 {
		t.Fatalf("got %v %v", q, err)
	}
	if q[0].Proposal.ID != p2.ID || q[1].Proposal.ID != p1.ID || q[2].Proposal.ID != p3.ID {
		t.Fatalf("the oldest approval goes first: %v %v %v", q[0].Proposal.ID, q[1].Proposal.ID, q[2].Proposal.ID)
	}
	if len(q[0].WaitsFor) != 0 || len(q[1].WaitsFor) != 1 || q[1].WaitsFor[0] != p2.ID || len(q[2].WaitsFor) != 0 {
		t.Fatalf("p1 waits for p2: %+v", q)
	}
	if waits, err := r.svc.NextInQueue(ctx, p1.ID); err != nil || len(waits) != 1 {
		t.Fatalf("got %v %v", waits, err)
	}
}
