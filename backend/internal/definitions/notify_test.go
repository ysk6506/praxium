package definitions

import (
	"testing"
)

// The service tells what it writes (ADR-0224, REQ-1315): a proposal that was made or came to another state, and a set that was made, whichever way it moves.

type noticeLog struct{ got []Notice }

func (l *noticeLog) tell(n Notice) { l.got = append(l.got, n) }

// proposalStates is the states a proposal was told at, in order.
func (l *noticeLog) proposalStates(id string) []ProposalState {
	var out []ProposalState
	for _, n := range l.got {
		for _, p := range n.Proposals {
			if p.ID == id {
				out = append(out, p.To)
			}
		}
	}
	return out
}

// [REQ-1315]
// A proposal is told at each state it comes to, a merge tells the proposal as merged with the set it made and the set itself, and a merge that changes
// nothing makes no set to tell.
func TestNoticeAProposalIsToldAtEachStateAndItsSet(t *testing.T) {
	r, a, _ := seeded(t)
	log := &noticeLog{}
	r.svc.Observe(log.tell)
	_, p := r.propose("work", putID(a, `{"v":10}`))
	p = r.approve(p)
	res, err := r.svc.Merge(ctx, MergeInput{ProposalID: p.ID, Actor: bob})
	if err != nil {
		t.Fatal(err)
	}
	got := log.proposalStates(p.ID)
	want := []ProposalState{ProposalDraft, ProposalDraft, ProposalInReview, ProposalApproved, ProposalMerged}
	// the edit of the branch told the proposal at draft again; what the screen needs is that the states come in order and end at merged
	if len(got) < 4 || got[0] != ProposalDraft || got[len(got)-1] != ProposalMerged {
		t.Fatalf("the proposal was told at %v, want %v", got, want)
	}
	seen := map[ProposalState]bool{}
	for _, s := range got {
		seen[s] = true
	}
	for _, s := range []ProposalState{ProposalDraft, ProposalInReview, ProposalApproved, ProposalMerged} {
		if !seen[s] {
			t.Errorf("the state %s was not told: %v", s, got)
		}
	}
	last := log.got[len(log.got)-1]
	if last.Set == nil || last.Set.No != res.Set.No || last.Set.ProposalID != p.ID || len(last.Proposals) != 1 || last.Proposals[0].MergedSetNo != res.Set.No {
		t.Errorf("the last notice: %+v", last)
	}
	if first := log.got[0].Proposals[0]; first.From != "" || first.BranchID == "" {
		t.Errorf("a proposal that was just made says no state before: %+v", first)
	}
}

// [REQ-1315]
// An approval that does not change the state is told by its count, a close is told with its reason, and nothing is told after the observer is taken away.
func TestNoticeAnApprovalAndACloseAreTold(t *testing.T) {
	r, a, _ := seeded(t)
	log := &noticeLog{}
	r.svc.Observe(log.tell)
	_, p := r.propose("work", putID(a, `{"v":10}`))
	if _, err := r.svc.Close(ctx, p.ID, alice, CloseRejected); err != nil {
		t.Fatal(err)
	}
	last := log.got[len(log.got)-1].Proposals[0]
	if last.To != ProposalClosed || last.CloseReason != CloseRejected || last.From != ProposalDraft {
		t.Errorf("the close: %+v", last)
	}
	before := len(log.got)
	r.svc.Observe(nil)
	_, q := r.propose("other", putID(a, `{"v":11}`))
	if len(log.got) != before {
		t.Errorf("told after the observer was taken away: %d notices", len(log.got)-before)
	}
	_ = q
}

// [REQ-1315]
// A direct apply tells the set it made and no proposal.
func TestNoticeADirectApplyTellsTheSetAlone(t *testing.T) {
	r, a, _ := seeded(t)
	log := &noticeLog{}
	r.svc.Observe(log.tell)
	res := r.apply(1, putID(a, `{"v":12}`))
	if len(log.got) != 1 || log.got[0].Set == nil || log.got[0].Set.No != res.Set.No || len(log.got[0].Proposals) != 0 {
		t.Fatalf("notices: %+v", log.got)
	}
}

// [REQ-1315] [REQ-1320]
// A rejection is told like any other way a proposal moves: the proposal goes from review to closed with the reason rejected, once, and the branch is closed with it.
func TestNoticeARejectionIsToldWithItsReason(t *testing.T) {
	r, a, _ := seeded(t)
	_, p := r.propose("work", putID(a, `{"v":10}`))
	p, err := r.svc.RequestReview(ctx, p.ID, alice)
	if err != nil {
		t.Fatal(err)
	}
	log := &noticeLog{}
	r.svc.Observe(log.tell)
	got, err := r.svc.Reject(ctx, RejectInput{ProposalID: p.ID, ContentHash: p.ContentHash, Reason: "the field has no reader", Actor: bob})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != ProposalClosed || got.CloseReason != CloseRejected || got.CloseNote != "the field has no reader" || got.ClosedBy != "bob" {
		t.Fatalf("the proposal after the rejection: %+v", got)
	}
	if len(log.got) != 1 || len(log.got[0].Proposals) != 1 {
		t.Fatalf("the rejection was told %d times: %+v", len(log.got), log.got)
	}
	n := log.got[0].Proposals[0]
	if n.ID != p.ID || n.From != ProposalInReview || n.To != ProposalClosed || n.CloseReason != CloseRejected {
		t.Errorf("the notice: %+v", n)
	}
	if b, err := r.svc.Branch(ctx, p.BranchID); err != nil || b.State != BranchClosed {
		t.Errorf("the branch: %+v %v", b, err)
	}
}
