package proposalcheck

import (
	"errors"
	"fmt"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
)

// classifyIdentityExceptions grades a change of the exceptions of identity (ADR-0242): a row that decides two objects to be one is R2, because the merge it makes moves
// the links and the values of an object to the other and is only taken back by a split; a row that decides two objects to be two is R1, and so is the removal of a
// row, which changes no object. A body that cannot be read is R3.
func classifyIdentityExceptions(e definitions.BranchEntry, old *definitions.ResolvedItem) verdict {
	if e.Op == definitions.OpRemove {
		return verdict{R1, CodeIdentityRemoved, "the decisions of a type are removed; the objects already merged stay merged, and the pairs decided to be two may be raised again", false, false}
	}
	after, problems := duplicates.ParseExceptions(e.Body)
	if len(problems) > 0 {
		return unreadable(e, errors.New(problems[0].Message))
	}
	had := map[string]duplicates.ExceptionRow{}
	if old != nil {
		before, _ := duplicates.ParseExceptions(old.Body)
		for _, r := range before.Rows {
			had[r.Key()] = r
		}
	}
	merges, others := 0, 0
	for _, r := range after.Rows {
		if prior, ok := had[r.Key()]; ok && prior.Verdict == r.Verdict && prior.Survivor == r.Survivor {
			continue
		}
		if r.Verdict == duplicates.VerdictSame {
			merges++
		} else {
			others++
		}
	}
	if merges > 0 {
		return verdict{R2, CodeIdentityMerge, fmt.Sprintf("%d pair(s) of objects are decided to be one thing; the merge moves the links and the values of one object to the other", merges), false, false}
	}
	return verdict{R1, CodeIdentityDifferent, fmt.Sprintf("%d pair(s) of objects are decided to be two things (or a decision is taken out); no object changes", others), false, false}
}
