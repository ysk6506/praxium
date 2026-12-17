package definitions

import (
	"context"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// MergeInput merges an approved proposal into the main line.
type MergeInput struct {
	ProposalID string
	Actor      Actor
	// Baseline is the hash of what stands outside the items for the new set; empty keeps the one of the head.
	Baseline string
	// Counters are raised in the same write as the set.
	Counters map[string]int64
	// Check, when given, judges the whole merged set just before the write; a problem stops the merge.
	Check CheckFunc
	// Need, when given, is what the risk of the proposal asks of its approvals now; the merge is refused when the approvals
	// it holds are fewer (REQ-220). The risk is computed again at the merge, because the main line may have moved since.
	Need *ApprovalNeed
	// Solo says that the policy of the deployment allows a solo approval (it lowers the count of approvals to one).
	Solo bool
}

// MergeResult is what a merge made. When Changed is false the branch changed nothing on the head: the proposal is
// merged and no set was made, and Set is the head.
type MergeResult struct {
	Set      Set
	Changed  bool
	Proposal Proposal
}

// Merge puts the branch of an approved proposal on the head. A branch whose base is not the head is merged if none of
// its items was changed on the main line since the base; otherwise it is refused as stale and nothing is written (no
// three-way merge and no resolving of conflicts). The check runs on the merged set last. The set, the revisions, the
// ledger, the head and the new state of the branch and the proposal are one atomic write, so a merge that fails leaves
// the branch and the proposal as they were.
func (s *Service) Merge(ctx context.Context, in MergeInput) (MergeResult, error) {
	if err := s.checkActor(in.Actor); err != nil {
		return MergeResult{}, err
	}
	b, p, err := s.loadPairOfProposal(ctx, in.ProposalID)
	if err != nil {
		return MergeResult{}, err
	}
	if p.State != ProposalApproved || b.State != BranchOpen || p.ContentHash != b.ContentHash {
		return MergeResult{}, kernel.Errorf(kernel.CodeConflict, "the proposal %q is %s; only an approved proposal with the content that was approved is merged", p.ID, p.State)
	}
	if err := checkNeed(in, p); err != nil {
		return MergeResult{}, err
	}
	head, headNo, err := s.loadHead(ctx)
	if err != nil {
		return MergeResult{}, err
	}
	entries, err := s.rebaseEntries(ctx, b, head, headNo)
	if err != nil {
		return MergeResult{}, err
	}
	semantic, err := s.semanticConflicts(ctx, b, head)
	if err != nil {
		return MergeResult{}, err
	}
	if len(semantic) > 0 {
		return MergeResult{}, conflictRefusal(semantic)
	}
	rebased := b
	rebased.Entries = entries
	if err := s.runCheck(ctx, in.Check, head, rebased); err != nil {
		return MergeResult{}, err
	}
	return s.writeMerge(ctx, in, b, entries, p, head)
}

// checkStale refuses a branch that touches an item the main line has changed since the base.
func (s *Service) checkStale(ctx context.Context, b Branch, head *Set, headNo int64) error {
	if b.BaseSetNo == headNo {
		return nil
	}
	baseSet, err := s.loadSetOrEmpty(ctx, b.BaseSetNo)
	if err != nil {
		return err
	}
	base, cur := entryMap(baseSet), entryMap(head)
	var items []string
	for _, e := range b.Entries {
		if base[e.ItemID].ContentHash != cur[e.ItemID].ContentHash {
			items = append(items, e.ItemID)
		}
	}
	if len(items) == 0 {
		return nil
	}
	sort.Strings(items)
	return staleError(b.BaseSetNo, headNo, items)
}

func (s *Service) runCheck(ctx context.Context, check CheckFunc, head *Set, b Branch) error {
	if check == nil {
		return nil
	}
	items, err := s.resolve(ctx, headEntries(head))
	if err != nil {
		return err
	}
	if problems := check(ctx, overlayItems(items, b.Entries)); len(problems) > 0 {
		return checkFailed(problems)
	}
	return nil
}

func headEntries(head *Set) []SetEntry {
	if head == nil {
		return nil
	}
	return head.Entries
}

func (s *Service) writeMerge(ctx context.Context, in MergeInput, b Branch, entries []BranchEntry, p Proposal, head *Set) (MergeResult, error) {
	changes := make([]Change, len(entries))
	for i, e := range entries {
		changes[i] = Change{ItemID: e.ItemID, Kind: e.Kind, Name: e.Name, SchemaVersion: e.SchemaVersion, Body: e.Body, Remove: e.Op == OpRemove}
	}
	now := s.now()
	merged := func(setNo int64) (BranchWrite, ProposalWrite) {
		mb, mp := b, p
		mb.State, mb.UpdatedAt = BranchMerged, now
		mp.State, mp.MergedSetNo, mp.UpdatedAt = ProposalMerged, setNo, now
		return BranchWrite{Branch: mb, Expect: b.Version}, ProposalWrite{Proposal: mp, Expect: p.Version}
	}
	res, err := s.applyOn(ctx, head, ApplyInput{Origin: p.Origin, Baseline: in.Baseline, Changes: changes,
		Counters: in.Counters, Actor: in.Actor, Message: p.Title}, p.ID,
		func(w *Write, pl planned) {
			bw, pw := merged(pl.set.No)
			w.Branches, w.Proposals = append(w.Branches, bw), append(w.Proposals, pw)
		})
	if err != nil {
		return MergeResult{}, err
	}
	if !res.Changed {
		bw, pw := merged(res.Set.No)
		if err := s.commit(ctx, Write{Branches: []BranchWrite{bw}, Proposals: []ProposalWrite{pw}}, p); err != nil {
			return MergeResult{}, err
		}
	}
	return s.mergeResult(ctx, res, p.ID)
}

func (s *Service) mergeResult(ctx context.Context, res ApplyResult, proposalID string) (MergeResult, error) {
	merged, err := s.store.Proposal(ctx, proposalID)
	if err != nil {
		return MergeResult{}, err
	}
	return MergeResult{Set: res.Set, Changed: res.Changed, Proposal: merged}, nil
}

// overlayItems lays the entries of a branch on items: removals leave, adds and modifications put their content in.
func overlayItems(items []ResolvedItem, entries []BranchEntry) []ResolvedItem {
	byID := make(map[string]ResolvedItem, len(items)+len(entries))
	for _, it := range items {
		byID[it.ItemID] = it
	}
	for _, e := range entries {
		if e.Op == OpRemove {
			delete(byID, e.ItemID)
			continue
		}
		byID[e.ItemID] = ResolvedItem{ItemID: e.ItemID, Kind: e.Kind, Name: e.Name, ContentHash: e.ContentHash,
			SchemaVersion: e.SchemaVersion, Body: e.Body}
	}
	out := make([]ResolvedItem, 0, len(byID))
	for _, it := range byID {
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ItemID < out[j].ItemID })
	return out
}

func hasSoloApproval(p Proposal) bool {
	for _, a := range p.Approvals {
		if a.Solo {
			return true
		}
	}
	return false
}

func needRoles(n ApprovalNeed) string {
	if len(n.Roles) == 0 {
		return "anyone who may approve"
	}
	return "one of " + strings.Join(n.Roles, ", ")
}

// checkNeed refuses a merge whose proposal has fewer approvals than the risk asks for now.
func checkNeed(in MergeInput, p Proposal) error {
	if in.Need == nil || in.Need.Met(p.Approvals, p.ContentHash, in.Solo && hasSoloApproval(p)) {
		return nil
	}
	return refuseApproval(RefusedNeed, nil, "the proposal %q needs %d approval(s) by %s and has %d", p.ID, max(in.Need.Count, 1), needRoles(*in.Need), len(p.Approvals))
}
