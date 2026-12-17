package definitions

import (
	"context"
)

// rebaseEntries gives the entries of a branch as they are put on the head. An item that the main line changed after the base is stale, unless its kind is merged by
// row (Config.Rebase) and the change of the branch fits with the change of the main line: its entry then holds the merged body. The entries of the branch are not changed;
// a branch is kept as it was written.
func (s *Service) rebaseEntries(ctx context.Context, b Branch, head *Set, headNo int64) ([]BranchEntry, error) {
	err := s.checkStale(ctx, b, head, headNo)
	if err == nil {
		return b.Entries, nil
	}
	stale, ok := err.(*StaleError)
	if !ok || s.rebase == nil {
		return nil, err
	}
	baseSet, err := s.loadSetOrEmpty(ctx, b.BaseSetNo)
	if err != nil {
		return nil, err
	}
	base, cur := entryMap(baseSet), entryMap(head)
	staleSet := map[string]bool{}
	for _, id := range stale.Items {
		staleSet[id] = true
	}
	out := append([]BranchEntry(nil), b.Entries...)
	var left []string
	for i, e := range out {
		if !staleSet[e.ItemID] {
			continue
		}
		merged, ok, err := s.rebaseOne(ctx, e, base[e.ItemID], cur[e.ItemID])
		if err != nil {
			return nil, err
		}
		if !ok {
			left = append(left, e.ItemID)
			continue
		}
		hash, err := RevisionHash(e.Kind, e.SchemaVersion, merged)
		if err != nil {
			return nil, err
		}
		out[i].Body, out[i].ContentHash, out[i].BaseHash = merged, hash, cur[e.ItemID].ContentHash
	}
	if len(left) > 0 {
		return nil, staleError(b.BaseSetNo, headNo, left)
	}
	return out, nil
}

// rebaseOne merges the body of one entry with the body of the head; false when the entry is not one that is merged that way.
func (s *Service) rebaseOne(ctx context.Context, e BranchEntry, baseAt, headAt SetEntry) ([]byte, bool, error) {
	if e.Op == OpRemove || e.Kind == "" || headAt.ItemID == "" {
		return nil, false, nil
	}
	refs := []SetEntry{headAt}
	if baseAt.ItemID != "" {
		refs = append(refs, baseAt)
	}
	items, err := s.resolve(ctx, refs)
	if err != nil {
		return nil, false, err
	}
	var baseBody []byte
	if baseAt.ItemID != "" {
		baseBody = items[1].Body
	}
	merged, ok := s.rebase(e.Kind, baseBody, items[0].Body, e.Body)
	return merged, ok, nil
}
