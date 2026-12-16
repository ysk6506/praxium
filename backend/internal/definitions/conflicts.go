package definitions

import (
	"context"
	"fmt"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// ConflictClass tells what kind of conflict a branch has with the main line (REQ-128).
type ConflictClass string

// The classes of conflict.
const (
	// ConflictSameItem: the branch and the main line both changed the item since the base.
	ConflictSameItem ConflictClass = "same_item"
	// ConflictSemantic: no item is changed twice, but the changes do not fit together; two items would hold one name.
	ConflictSemantic ConflictClass = "semantic"
	// ConflictResult: the set the merge would make fails the check.
	ConflictResult ConflictClass = "result"
)

// Conflict is one thing that stops a merge.
type Conflict struct {
	Class   ConflictClass `json:"class"`
	ItemID  string        `json:"item_id,omitempty"`
	Code    string        `json:"code"`
	Message string        `json:"message"`
}

// ConflictReport is every conflict a branch has with the head now; it writes nothing.
type ConflictReport struct {
	BaseSetNo int64      `json:"base_set_no"`
	HeadSetNo int64      `json:"head_set_no"`
	Conflicts []Conflict `json:"conflicts"`
}

// Clear tells whether nothing stops the merge.
func (r ConflictReport) Clear() bool { return len(r.Conflicts) == 0 }

// ConflictError is the refusal to merge a branch whose changes do not fit with the main line (a semantic conflict).
type ConflictError struct {
	Conflicts []Conflict
	err       *kernel.Error
}

// Error implements error.
func (e *ConflictError) Error() string { return e.err.Error() }

// Unwrap gives the kernel error that carries the code (conflict).
func (e *ConflictError) Unwrap() error { return e.err }

// Conflicts lists the conflicts of a branch with the head: the items both changed, the items that would share a name,
// and, with a check, what the merged set fails. Nothing is written.
func (s *Service) Conflicts(ctx context.Context, branchID string, check CheckFunc) (ConflictReport, error) {
	b, err := s.store.Branch(ctx, branchID)
	if err != nil {
		return ConflictReport{}, err
	}
	head, headNo, err := s.loadHead(ctx)
	if err != nil {
		return ConflictReport{}, err
	}
	rep := ConflictReport{BaseSetNo: b.BaseSetNo, HeadSetNo: headNo, Conflicts: []Conflict{}}
	entries, err := s.rebaseEntries(ctx, b, head, headNo)
	if err != nil {
		stale, ok := err.(*StaleError)
		if !ok {
			return ConflictReport{}, err
		}
		for _, id := range stale.Items {
			rep.Conflicts = append(rep.Conflicts, Conflict{Class: ConflictSameItem, ItemID: id, Code: "changed_on_main",
				Message: fmt.Sprintf("the item %s was changed on the main line (D-%d) after the base of the branch (D-%d)", id, headNo, b.BaseSetNo)})
		}
	}
	semantic, err := s.semanticConflicts(ctx, b, head)
	if err != nil {
		return ConflictReport{}, err
	}
	rep.Conflicts = append(rep.Conflicts, semantic...)
	if check != nil && len(rep.Conflicts) == 0 {
		items, err := s.resolve(ctx, headEntries(head))
		if err != nil {
			return ConflictReport{}, err
		}
		for _, pr := range check(ctx, overlayItems(items, entries)) {
			rep.Conflicts = append(rep.Conflicts, Conflict{Class: ConflictResult, ItemID: pr.ItemID, Code: pr.Code, Message: pr.Message})
		}
	}
	return rep, nil
}

type nameSlot struct{ kind, name string }

// semanticConflicts finds items of the merged set that hold one kind and name under two IDs, where the branch put one
// of them (an added item whose name the main line took meanwhile, or a name taken twice by the branch).
func (s *Service) semanticConflicts(ctx context.Context, b Branch, head *Set) ([]Conflict, error) {
	var ids []string
	for _, e := range headEntries(head) {
		ids = append(ids, e.ItemID)
	}
	known, err := s.store.Items(ctx, ids)
	if err != nil {
		return nil, err
	}
	owners, mine := nameOwners(known, b.Entries)
	var out []Conflict
	for sl, list := range owners {
		if len(list) < 2 {
			continue
		}
		sort.Strings(list)
		for _, id := range list {
			if mine[id] {
				out = append(out, Conflict{Class: ConflictSemantic, ItemID: id, Code: "name_taken",
					Message: fmt.Sprintf("the %s %q would be held by more than one item (%v)", sl.kind, sl.name, list)})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ItemID < out[j].ItemID })
	return out, nil
}

// nameOwners lists, for each kind and name, the items of the merged set that hold it, and which of them the branch put.
func nameOwners(known map[string]Item, entries []BranchEntry) (map[nameSlot][]string, map[string]bool) {
	owners := map[nameSlot][]string{}
	gone := map[string]bool{}
	for _, e := range entries {
		gone[e.ItemID] = gone[e.ItemID] || e.Op == OpRemove
	}
	for id, it := range known {
		if !gone[id] {
			owners[nameSlot{it.Kind, it.Name}] = append(owners[nameSlot{it.Kind, it.Name}], id)
		}
	}
	mine := map[string]bool{}
	for _, e := range entries {
		if _, held := known[e.ItemID]; e.Op == OpRemove || held && e.Op == OpModify {
			continue // a removal leaves, and a modification keeps the name of the item
		}
		mine[e.ItemID] = true
		owners[nameSlot{e.Kind, e.Name}] = append(owners[nameSlot{e.Kind, e.Name}], e.ItemID)
	}
	return owners, mine
}

func conflictRefusal(list []Conflict) error {
	return &ConflictError{Conflicts: list,
		err: kernel.Errorf(kernel.CodeConflict, "%d conflict(s) with the main line; nothing was merged: %s", len(list), list[0].Message)}
}
