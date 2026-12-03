package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// A one-shot proposal (ADR-0142 decision 3 and 4, ADR-0143): a command that changes the definitions makes its new set
// D-n through the store's own branch, proposal, review, approval and merge, one after the other, and leaves nothing
// open when a step fails. "model apply", "ingest import" (and "ingest run -data-dir", which imports first) write only
// this way; no product code applies changes to the main line directly.

// staleBranchAge is how old a branch of a one-shot command must be before the next run of that command closes it: a
// younger one may be the branch of a run that is still going on.
const staleBranchAge = time.Hour

// oneShot is what a command asks of the definitions.
type oneShot struct {
	// command names the command, as in "model apply": it marks the branches the command opens.
	command  string
	origin   definitions.Origin
	actor    definitions.Actor
	message  string
	changes  []definitions.Change
	counters map[string]int64
	// review is the policy that asks for the approval of another party; then the proposal is left in review.
	review bool
	// check judges the set the changes would make; the same function judges the merged set in the merge.
	check setCheck
}

// oneShotResult is what came of it. When changed is false nothing was merged and set is the head; a proposal that
// waits in review (inReview) has no set.
type oneShotResult struct {
	changed  bool
	inReview bool
	set      definitions.Set
	proposal definitions.Proposal
	// notes are lines about the branches that are open, for the output.
	notes []string
	// ties are the ties of the ranks of the set the changes make (ADR-0154): two sources that give an attribute with the same ranks.
	ties []ingest.RankTie
}

// branchName is the name of the branches the command opens: it is the mark by which the command finds the ones it
// left. A branch left in review on purpose has another name, so that it is not closed as left behind.
func (o oneShot) branchName() string {
	if o.review {
		return "review/" + strings.ReplaceAll(o.command, " ", "-")
	}
	return o.sweptName()
}

// sweptName is the name of the branches of the command that a later run closes when they are left over an hour.
func (o oneShot) sweptName() string { return "one-shot/" + strings.ReplaceAll(o.command, " ", "-") }

// title is the title of the proposal, which the merged set keeps as its message: the message of the command, cut to
// what a title may be (the whole message stays in the summary of the proposal), or the command.
func (o oneShot) title() string {
	text := strings.TrimSpace(o.message)
	if text == "" {
		return "praxium " + o.command
	}
	if len(text) <= definitions.DefaultMaxNameLen {
		return text
	}
	cut := definitions.DefaultMaxNameLen - len("...")
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "..."
}

// proposeOnce makes the changes a new set of the definitions of the folder, against the standard model of this build
// (the baseline of every set it makes). The changes are first laid on the head and judged; nothing is written when
// they are wrong or change nothing. Then the branches the command left open for over an hour are closed, and a
// branch on the head is opened, edited, put in review, approved under the policy and merged with the same check. A
// step that fails closes the branch and the proposal, with the reason, and returns why.
func proposeOnce(ctx context.Context, st *modelState, clock kernel.Clock, o oneShot) (oneShotResult, error) {
	head, items, err := headWithItems(ctx, st.svc)
	if err != nil {
		return oneShotResult{}, err
	}
	laid, changed, err := layOn(items, o.changes)
	if err != nil {
		return oneShotResult{}, err
	}
	plans, err := o.check.compiled(ctx, laid)
	if err != nil {
		return oneShotResult{}, err
	}
	ties := ingest.RankTies(plans)
	if !changed {
		return oneShotResult{set: head, ties: ties}, nil
	}
	notes, err := sweepBranches(ctx, st.svc, clock, o)
	if err != nil {
		return oneShotResult{}, err
	}
	b, p, err := st.svc.CreateBranch(ctx, definitions.CreateBranchInput{Name: o.branchName(), Title: o.title(), Summary: o.message,
		Origin: o.origin, Actor: o.actor})
	if err != nil {
		return oneShotResult{notes: notes, ties: ties}, err
	}
	res, err := carry(ctx, st, o, b, p)
	res.notes, res.ties = notes, ties
	if err != nil {
		return res, closeAfter(ctx, st.svc, p.ID, o.actor, err)
	}
	return res, nil
}

// carry takes an opened branch through the steps to the merge.
func carry(ctx context.Context, st *modelState, o oneShot, b definitions.Branch, p definitions.Proposal) (oneShotResult, error) {
	b, p, err := st.svc.EditBranch(ctx, definitions.EditBranchInput{BranchID: b.ID, ExpectVersion: b.Version, Changes: o.changes, Actor: o.actor})
	if err != nil {
		return oneShotResult{proposal: p}, err
	}
	if len(b.Entries) == 0 {
		// the head took the same content after it was read: nothing to merge
		closed, err := st.svc.Close(ctx, p.ID, o.actor, definitions.CloseAbandoned)
		head, _, herr := st.svc.Head(ctx)
		return oneShotResult{proposal: closed, set: head}, errors.Join(err, herr)
	}
	return reviewAndMerge(ctx, st, o, p)
}

// reviewAndMerge takes the proposal of a branch that holds its changes through the review, the approval under the
// policy and the merge with the check: the steps a one-shot proposal and a revert (whose branch the restore of the
// store opens with its changes) share.
func reviewAndMerge(ctx context.Context, st *modelState, o oneShot, p definitions.Proposal) (oneShotResult, error) {
	p, err := st.svc.RequestReview(ctx, p.ID, o.actor)
	if err != nil {
		return oneShotResult{proposal: p}, err
	}
	if o.review {
		return oneShotResult{inReview: true, proposal: p}, nil
	}
	if p, err = st.svc.Approve(ctx, definitions.ApproveInput{ProposalID: p.ID, ContentHash: p.ContentHash, Actor: o.actor,
		Policy: definitions.Policy{SoloApproval: true}}); err != nil {
		return oneShotResult{proposal: p}, err
	}
	merged, err := st.svc.Merge(ctx, definitions.MergeInput{ProposalID: p.ID, Actor: o.actor, Baseline: st.std.Hash().String(),
		Counters: o.counters, Check: o.check.mergeCheck()})
	if err != nil {
		return oneShotResult{proposal: p}, err
	}
	return oneShotResult{changed: merged.Changed, set: merged.Set, proposal: merged.Proposal}, nil
}

// closeAfter closes the proposal of a step that failed and says why nothing was merged. A proposal the check refused
// is closed as rejected, any other as abandoned. When even the close fails, the branch is left to the next run.
func closeAfter(ctx context.Context, svc *definitions.Service, proposalID string, actor definitions.Actor, cause error) error {
	reason := definitions.CloseAbandoned
	var failed *definitions.CheckFailedError
	if errors.As(cause, &failed) {
		reason = definitions.CloseRejected
		lines := make([]string, len(failed.Problems))
		for i, pr := range failed.Problems {
			lines[i] = pr.Message
		}
		cause = kernel.Wrap(kernel.CodeOf(cause), cause, "the merged set failed its check: "+strings.Join(lines, "; "))
	}
	if _, err := svc.Close(ctx, proposalID, actor, reason); err != nil {
		return kernel.Wrap(kernel.CodeOf(cause), cause, fmt.Sprintf("nothing was merged, and the proposal %s could not be closed (%s); "+
			"the next run of the command closes it once it is an hour old", proposalID, errText(err)))
	}
	return kernel.Wrap(kernel.CodeOf(cause), cause, fmt.Sprintf("nothing was merged; the proposal %s is closed (%s)", proposalID, reason))
}

// headWithItems reads the head and its items; a store without a head has neither.
func headWithItems(ctx context.Context, svc *definitions.Service) (definitions.Set, []definitions.ResolvedItem, error) {
	head, ok, err := svc.Head(ctx)
	if err != nil || !ok {
		return definitions.Set{}, nil, err
	}
	items, err := svc.SetItems(ctx, head.No)
	return head, items, err
}

// layOn lays the changes on the items of the head, as the merge will: the result is the set the changes make, in the
// order of the item IDs with the new items last, and changed says whether any change differs from what the head holds.
func layOn(items []definitions.ResolvedItem, changes []definitions.Change) ([]definitions.ResolvedItem, bool, error) {
	byID := make(map[string]definitions.ResolvedItem, len(items))
	for _, it := range items {
		byID[it.ItemID] = it
	}
	var added []definitions.ResolvedItem
	changed := false
	for _, c := range changes {
		have, had := byID[c.ItemID]
		if c.Remove {
			delete(byID, c.ItemID)
			changed = true
			continue
		}
		body, err := definitions.NormalizeBody(c.Body)
		if err != nil {
			return nil, false, err
		}
		kind, name := c.Kind, c.Name
		if had {
			kind, name = have.Kind, have.Name
		}
		hash, err := definitions.RevisionHash(kind, c.SchemaVersion, body)
		if err != nil {
			return nil, false, err
		}
		it := definitions.ResolvedItem{ItemID: c.ItemID, Kind: kind, Name: name, ContentHash: hash, SchemaVersion: c.SchemaVersion, Body: body}
		changed = changed || !had || have.ContentHash != hash
		if c.ItemID == "" {
			added = append(added, it)
		} else {
			byID[c.ItemID] = it
		}
	}
	out := make([]definitions.ResolvedItem, 0, len(byID)+len(added))
	for _, it := range byID {
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ItemID < out[j].ItemID })
	return append(out, added...), changed, nil
}

// sweepBranches closes the branches the command left open for over an hour (by the clock it was given) as abandoned,
// and says how many branches stay open, with a warning when they come near the limit of the store. A branch another
// party changed meanwhile, a younger branch of the command and every branch of another name are left as they are.
func sweepBranches(ctx context.Context, svc *definitions.Service, clock kernel.Clock, o oneShot) ([]string, error) {
	open, err := svc.Branches(ctx, definitions.BranchOpen)
	if err != nil {
		return nil, err
	}
	cutoff := clock.Now().Add(-staleBranchAge)
	var closed []string
	left, recent := 0, 0
	for _, b := range open {
		if b.Name != o.sweptName() {
			left++
			continue
		}
		if !b.UpdatedAt.Before(cutoff) {
			left, recent = left+1, recent+1
			continue
		}
		if _, err := svc.Close(ctx, b.ProposalID, o.actor, definitions.CloseAbandoned); err != nil {
			if kernel.CodeOf(err) != kernel.CodeConflict {
				return nil, err
			}
			left++
			continue
		}
		closed = append(closed, b.ProposalID)
	}
	return branchNotes(o, closed, left, recent), nil
}

// branchNotes are the lines about the open branches.
func branchNotes(o oneShot, closed []string, left, recent int) []string {
	var notes []string
	if len(closed) > 0 {
		notes = append(notes, fmt.Sprintf("closed %d proposal(s) that an earlier praxium %s left open for over an hour (abandoned): %s",
			len(closed), o.command, strings.Join(closed, ", ")))
	}
	if left > 0 {
		line := fmt.Sprintf("open branches: %d", left)
		if recent > 0 {
			line += fmt.Sprintf(" (%d of them opened by praxium %s less than an hour ago and left alone: another run may be at them)", recent, o.command)
		}
		notes = append(notes, line)
	}
	if limit := definitions.DefaultMaxOpenBranches; (left+1)*5 > limit*4 {
		notes = append(notes, fmt.Sprintf("warning: with this one %d of at most %d branches are open; at the limit no change can be stored", left+1, limit))
	}
	return notes
}

// inReviewError is the end of a command whose proposal waits for the approval of another party.
func inReviewError(command, proposalID string) error {
	return kernel.Errorf(kernel.CodeConflict, "nothing was merged: the proposal %s waits in review, as -solo-approval=false asks for the approval of another party. "+
		"praxium has no command to approve and merge yet (it comes with the roles of the open beta), so there is no reason to turn solo approval off for now; "+
		"run praxium %s again without -solo-approval=false", proposalID, command)
}
