package duplicates

import "context"

// MaxMergeHops is how many merges an old id is followed through: an object that was merged into one that was merged into another. A chain that is longer is not followed, and
// the id is not found, as an id the ledger has no merge of.
const MaxMergeHops = 8

// MergeStep says, for ids, the object each was merged into by one merge; an id with no merge is not in the answer. An adapter reads the ledger of the merges by the id of the
// absorbed object, one point lookup for each id.
type MergeStep func(ctx context.Context, ids []string) (map[string]string, error)

// FollowMerges gives, for each id that was merged into another object, the object it stands for now: the end of the chain of merges, at most MaxMergeHops long. An id with no merge
// is not in the answer, and neither is one whose chain comes back to an id it has been through (a cycle) or does not end within the hops. It asks step once for each hop with the
// ids that are still on the way, so the work is bounded by the hops and the number of ids, never by the size of the history.
func FollowMerges(ctx context.Context, ids []string, step MergeStep) (map[string]string, error) {
	at := map[string]string{} // where each id on the way stands now
	seen := map[string]map[string]bool{}
	for _, id := range ids {
		at[id], seen[id] = id, map[string]bool{id: true}
	}
	out := map[string]string{}
	for hop := 0; hop <= MaxMergeHops && len(at) > 0; hop++ {
		heads := map[string]bool{}
		for _, cur := range at {
			heads[cur] = true
		}
		list := make([]string, 0, len(heads))
		for h := range heads {
			list = append(list, h)
		}
		next, err := step(ctx, list)
		if err != nil {
			return nil, err
		}
		for id, cur := range at {
			into, merged := next[cur]
			switch {
			case !merged: // the chain ends here
				if cur != id {
					out[id] = cur
				}
				delete(at, id)
			case seen[id][into] || hop == MaxMergeHops: // a cycle, or a chain that does not end within the hops
				delete(at, id)
			default:
				at[id], seen[id][into] = into, true
			}
		}
	}
	return out, nil
}
