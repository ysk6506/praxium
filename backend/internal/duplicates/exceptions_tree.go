package duplicates

import "fmt"

// The decisions of one item as a whole (ADR-0266 decision 5): the rows of same are a tree (an object is absorbed once, and there is no ring), and the two objects of a
// row of different do not stand in one tree. A document that breaks this is not stored; one that is there already is read as it is (Check does not judge it), so that
// what a server holds never stops being read.

// The codes of the rows that contradict each other.
const (
	CodeContradiction = "identity_exceptions.row.contradiction"
	CodeMergedTwice   = "identity_exceptions.row.merged_twice"
	CodeAlreadySame   = "identity_exceptions.row.already_same"
)

// Contradictions judges the rows against each other. A same that names no survivor says which two are one but not which of them is absorbed, so it takes part in the
// trees and not in "absorbed twice".
func (d ExceptionsDoc) Contradictions() []Problem {
	tree := forest{}
	for i, r := range d.Rows {
		if r.Verdict == VerdictSame && len(r.Pair) == 2 && !tree.join(r.Pair[0], r.Pair[1]) {
			return []Problem{rowProblem(i, CodeAlreadySame, "the two are already one object through other decisions; there is nothing to decide")}
		}
	}
	if found := d.absorbedTwice(); found != nil {
		return found
	}
	for i, r := range d.Rows {
		if r.Verdict == VerdictDifferent && len(r.Pair) == 2 && tree.root(r.Pair[0]) == tree.root(r.Pair[1]) {
			return []Problem{rowProblem(i, CodeContradiction, "these two are one object through the decisions that say same; change one of those to different, then decide this pair")}
		}
	}
	return nil
}

func (d ExceptionsDoc) absorbedTwice() []Problem {
	gone := map[string]bool{}
	for i, r := range d.Rows {
		if r.Verdict != VerdictSame || len(r.Pair) != 2 || r.Survivor == "" {
			continue
		}
		absorbed := r.Pair[0]
		if absorbed == r.Survivor {
			absorbed = r.Pair[1]
		}
		if gone[absorbed] {
			return []Problem{rowProblem(i, CodeMergedTwice, "the object is already merged into another; decide that survivor and the other object instead")}
		}
		gone[absorbed] = true
	}
	return nil
}

func rowProblem(i int, code, message string) Problem {
	return problem(fmt.Sprintf("/rows/%d", i), code, nil, message)
}

// forest is a union of sets of ids.
type forest map[string]string

func (f forest) root(id string) string {
	for f[id] != "" {
		if up := f[f[id]]; up != "" {
			f[id] = up
		}
		id = f[id]
	}
	return id
}

// join puts the trees of two ids together, and says false when they are one already.
func (f forest) join(a, b string) bool {
	x, y := f.root(a), f.root(b)
	if x == y {
		return false
	}
	f[x] = y
	return true
}
