package duplicates

import (
	"context"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What a merge does to the keys of the children of the absorbed object (ADR-0263). A key that has a context is the key of the child within its parent: the identification index
// has the number of the first parent in its line and the id of every other parent in the signature of the line. A source names the parent by the key of the parent, which finds
// the survivor after a merge, so a child whose line stands under the absorbed object is not found, and a run makes it again. The merge therefore gives each child a second line
// under the survivor, the line the key would have if its parent had always been the survivor; a split takes those lines away.

// KeyRules is what the ledger needs of the model to find the lines that hang from a merged parent: where a link type stands among the contexts of the keys of a type, and the id of
// a type by its number.
type KeyRules struct {
	// Branches are the places the link type has among the contexts of the keys of the child type that come after the first (2 or 3), for a link that leaves the child
	// (childIsSource) or comes to it. The first context needs no rule: its parent is the context of the line.
	Branches func(childType, linkType int, childIsSource bool) []int
	// TypeID is the id of the object type that has the number.
	TypeID func(typeNo int) (string, bool)
}

// RecontextResult is what the ledger did for one merge: the lines it made and the pairs of children it raised as candidates.
type RecontextResult struct{ Lines, Pairs int }

// keyRules makes the rules of the model the reconciler reads.
func (r *Reconciler) keyRules() KeyRules {
	reg := r.Reg()
	return KeyRules{
		Branches: func(childType, linkType int, childIsSource bool) []int {
			ot, ok := reg.ObjectTypeByNo(childType)
			lt, okL := reg.LinkTypeByNo(linkType)
			if !ok || !okL {
				return nil
			}
			seen := map[int]bool{}
			for _, key := range ot.IdentityKeys {
				place := 0
				for _, c := range key.Components {
					if c.Context.IsZero() {
						continue
					}
					place++
					if place >= 2 && c.Context == lt.ID && c.Incoming != childIsSource {
						seen[place] = true
					}
				}
			}
			out := make([]int, 0, len(seen))
			for p := range seen {
				out = append(out, p)
			}
			sort.Ints(out)
			return out
		},
		TypeID: func(typeNo int) (string, bool) {
			ot, ok := reg.ObjectTypeByNo(typeNo)
			return ot.ID.String(), ok
		},
	}
}

// recontext gives the children of the absorbed object of a merge their lines under the survivor, once, and counts what it did into the summary. The lease of the KG is held by the
// caller or not needed: a run that makes a child at the same time makes a pair that the ledger raises.
func (r *Reconciler) recontext(ctx context.Context, kg graph.KGID, rec MergeRecord, sum *Summary) error {
	res, err := r.Ledger.Recontext(ctx, kg, rec, r.keyRules())
	if err != nil {
		return err
	}
	sum.Recontexted += res.Lines
	sum.Raised += res.Pairs
	if res.Lines > 0 || res.Pairs > 0 {
		r.audit("identity_merge_children_found_again", "kg", kg.String(), "survivor", rec.Survivor, "absorbed", rec.Absorbed, "lines_made", res.Lines, "pairs_raised", res.Pairs)
	}
	return nil
}

// rebind gives the survivor the records that stood under the absorbed object, once, and counts what it did into the summary.
func (r *Reconciler) rebind(ctx context.Context, kg graph.KGID, rec MergeRecord, sum *Summary) error {
	n, err := r.Ledger.Rebind(ctx, kg, rec)
	if err != nil {
		return err
	}
	sum.Rebound += n
	if n > 0 {
		r.audit("identity_merge_records_followed", "kg", kg.String(), "survivor", rec.Survivor, "absorbed", rec.Absorbed, "references_moved", n)
	}
	return nil
}

// mend does the work of a merge whose record has not had it: a merge of a release before this one, or one that the server died in the middle of. It takes the lease of the KG
// and leaves the merge to the next pass when an ingest run has it.
func (r *Reconciler) mend(ctx context.Context, kg graph.KGID, recs []MergeRecord, sum *Summary) error {
	for _, rec := range recs {
		if rec.State != MergeMerged || (rec.Recontexted && rec.Rebound) {
			continue
		}
		lease, err := r.Writer.Acquire(ctx, kg)
		if kernel.CodeOf(err) == graph.CodeLeaseHeld {
			sum.Waiting++
			continue
		}
		if err != nil {
			return err
		}
		err = r.mendOne(ctx, kg, rec, sum)
		if rerr := r.Writer.Release(ctx, lease); err == nil {
			err = rerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *Reconciler) mendOne(ctx context.Context, kg graph.KGID, rec MergeRecord, sum *Summary) error {
	if !rec.Rebound {
		if err := r.rebind(ctx, kg, rec, sum); err != nil {
			return err
		}
	}
	if !rec.Recontexted {
		return r.recontext(ctx, kg, rec, sum)
	}
	return nil
}
