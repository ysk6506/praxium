package definitions

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// ErrNothingToRestore is the answer to a restore of a set that has the content of the head already.
var ErrNothingToRestore = kernel.Errorf(kernel.CodeConflict, "the set already has the content of the head: nothing to restore")

// AdjustFunc is the caller's say over one item of a restore (ADR-0142 decision 19). The store does not know what an
// item means, so the caller decides what the restored set holds of an item whose content differs between the set
// (target; nil when the set does not have it) and the head (head; nil when the head does not have it). It returns
// the body the restored set holds, or nil for the default (the target's content, or no item when the target has
// none); drop leaves the item out of the restored set. An error stops the restore.
type AdjustFunc func(itemID, kind string, target, head *ResolvedItem) (body json.RawMessage, drop bool, err error)

// RestoreInput asks for the content of an earlier set to come back.
type RestoreInput struct {
	SetNo   int64
	Title   string
	Summary string
	Actor   Actor
	// Name is the name of the branch; empty is "restore-D-<n>".
	Name string
	// Adjust, when given, is called for every item that differs between the set and the head; nil restores every item
	// exactly as the set has it.
	Adjust AdjustFunc
}

// Restore opens a branch (origin restore) on the head whose changes make the head hold what the set D-n held: items
// that differ are put back as they were, items the set did not have are removed, and items it had and the head lost
// are added again; Adjust, when given, has the last word on each of them. Nothing is rewound: sets are never changed,
// and merging the proposal makes a new set after the head, with new revisions, after the checks and the approvals of
// any other proposal. When the head already has the content, ErrNothingToRestore is the answer.
func (s *Service) Restore(ctx context.Context, in RestoreInput) (Branch, Proposal, error) {
	entries, err := s.RestoreEntries(ctx, in)
	if err != nil {
		return Branch{}, Proposal{}, err
	}
	if len(entries) == 0 {
		return Branch{}, Proposal{}, ErrNothingToRestore
	}
	title := in.Title
	if title == "" {
		title = fmt.Sprintf("Restore D-%d", in.SetNo)
	}
	name := in.Name
	if name == "" {
		name = fmt.Sprintf("restore-D-%d", in.SetNo)
	}
	return s.openBranch(ctx, openBranch{name: name, title: title, summary: in.Summary,
		origin: OriginRestore, actor: in.Actor, entries: entries, restores: in.SetNo})
}

// RestoreEntries gives the changes of the branch Restore would open, and writes nothing: what a preview shows. An
// empty list means the head already has the content.
func (s *Service) RestoreEntries(ctx context.Context, in RestoreInput) ([]BranchEntry, error) {
	target, err := s.store.Set(ctx, in.SetNo)
	if err != nil {
		return nil, err
	}
	head, _, err := s.loadHead(ctx)
	if err != nil {
		return nil, err
	}
	return s.restoreEntries(ctx, target, head, in.Adjust)
}

// restoreEntries lists what the head must change to hold what the target holds.
func (s *Service) restoreEntries(ctx context.Context, target Set, head *Set, adjust AdjustFunc) ([]BranchEntry, error) {
	cur := entryMap(head)
	want := entryMap(&target)
	var differ []SetEntry
	for id, w := range want {
		if c, ok := cur[id]; !ok || c.ContentHash != w.ContentHash {
			differ = append(differ, w)
		}
	}
	for id, c := range cur {
		if _, ok := want[id]; !ok {
			differ = append(differ, c)
		}
	}
	sort.Slice(differ, func(i, j int) bool { return differ[i].ItemID < differ[j].ItemID })
	wanted, err := s.resolveOf(ctx, differ, want)
	if err != nil {
		return nil, err
	}
	have, err := s.resolveOf(ctx, differ, cur)
	if err != nil {
		return nil, err
	}
	var out []BranchEntry
	for _, e := range differ {
		entry, ok, err := restoreEntry(e.ItemID, wanted[e.ItemID], have[e.ItemID], adjust)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, entry)
		}
	}
	return out, nil
}

// resolveOf resolves the entries of the list that the set (by item ID) has, as that set has them.
func (s *Service) resolveOf(ctx context.Context, list []SetEntry, set map[string]SetEntry) (map[string]*ResolvedItem, error) {
	var refs []SetEntry
	for _, e := range list {
		if have, ok := set[e.ItemID]; ok {
			refs = append(refs, have)
		}
	}
	items, err := s.resolve(ctx, refs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*ResolvedItem, len(items))
	for i := range items {
		out[items[i].ItemID] = &items[i]
	}
	return out, nil
}

// restoreEntry is the change of one item that differs: by default the target's content (an add or a modify) or, for
// an item the target lacks, a removal; the adjustment may give another body or leave the item out. A result equal to
// what the head holds is no change.
func restoreEntry(id string, target, head *ResolvedItem, adjust AdjustFunc) (BranchEntry, bool, error) {
	from := target
	if from == nil {
		from = head
	}
	body, drop := json.RawMessage(nil), target == nil
	if target != nil {
		body = target.Body
	}
	if adjust != nil {
		got, out, err := adjust(id, from.Kind, target, head)
		if err != nil {
			return BranchEntry{}, false, err
		}
		if out {
			body, drop = nil, true
		} else if got != nil {
			body, drop = got, false
		}
	}
	if drop {
		if head == nil {
			return BranchEntry{}, false, nil
		}
		return BranchEntry{ItemID: id, Op: OpRemove, Kind: head.Kind, Name: head.Name, BaseHash: head.ContentHash}, true, nil
	}
	return putEntry(id, from, head, body)
}

// putEntry is the add or the modify that gives the item the body.
func putEntry(id string, from, head *ResolvedItem, raw json.RawMessage) (BranchEntry, bool, error) {
	body, err := NormalizeBody(raw)
	if err != nil {
		return BranchEntry{}, false, err
	}
	hash, err := RevisionHash(from.Kind, from.SchemaVersion, body)
	if err != nil {
		return BranchEntry{}, false, err
	}
	op, base := OpAdd, ""
	if head != nil {
		if head.ContentHash == hash {
			return BranchEntry{}, false, nil
		}
		op, base = OpModify, head.ContentHash
	}
	return BranchEntry{ItemID: id, Op: op, Kind: from.Kind, Name: from.Name, SchemaVersion: from.SchemaVersion,
		Body: body, ContentHash: hash, BaseHash: base}, true, nil
}
