package ingest

import (
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The read of the problems the records of a source of a KG have now (record_problem, ADR-0128), a page at a time (ADR-0148 decision 10,
// ADR-0154). Unlike the report of a run, a problem holds values of the source (the key, and what the reason says): a reader of it is one
// who may read the KG.

// The kinds of problem a record has that the later steps add to the kinds of the report (the context keys, ADR-0086).
const (
	ProblemContextParent = "context_parent_missing"
	ProblemMissingName   = "missing_name"
)

// RecordProblemKinds is the closed list of the kinds of problem a record can have, in the order of the store's own list (pgschema
// ProblemKinds, which a test of the store holds this one to).
func RecordProblemKinds() []string {
	return []string{
		ProblemUnreadable, ProblemDuplicateKey, ProblemShapeChanged, ProblemIncomplete, ProblemInvalidValue,
		ProblemMissingIdentity, ProblemOrphanValue, ProblemSourceConflict, ProblemIdentityConflict, ProblemLinkTarget,
		ProblemLinkAmbiguous, ProblemCardinality, ProblemExtraColumn, ProblemCellError, ProblemFormulaNoValue,
		ProblemContextParent, ProblemMissingName,
	}
}

// RecordProblem is a problem a record of a source has: the dataset, the natural key of the record (its parts joined with |), the field
// (a column, or empty for the whole record), the kind and why.
type RecordProblem struct {
	Dataset string
	Key     string
	Field   string
	Kind    string
	Reason  string
}

// KeyText is a natural key as a person reads it: its parts joined with | (as the report of a run writes the keys of its problems).
func KeyText(key string) string { return strings.ReplaceAll(key, keySep, "|") }

// KeyFromText is KeyText the other way: a natural key as a person writes it, with | between its parts, as the record has it.
func KeyFromText(text string) string { return strings.ReplaceAll(text, "|", keySep) }

// ProblemBefore is the order of the problems of a source: the dataset, the key, the field, the kind and the reason, each by its bytes (the
// store sorts and goes on by the same, in the collation "C"). Two problems the same in all five are one line.
func ProblemBefore(a, b RecordProblem) bool {
	switch {
	case a.Dataset != b.Dataset:
		return a.Dataset < b.Dataset
	case a.Key != b.Key:
		return a.Key < b.Key
	case a.Field != b.Field:
		return a.Field < b.Field
	case a.Kind != b.Kind:
		return a.Kind < b.Kind
	}
	return a.Reason < b.Reason
}

// MaxProblemPage is the most problems a page holds.
const MaxProblemPage = 1000

// ProblemPlace is where a page of the problems of a source ends: the dataset, the key, the field and the kind of its last problem, and how
// many problems of those four the pages so far gave (they come in the order of their reasons). A cursor holds the place and not the last
// reason, which holds values of the source and may be as long as a cell.
type ProblemPlace struct {
	Dataset string
	Key     string
	Field   string
	Kind    string
	Given   int
}

// ProblemQuery picks a page of the problems of a source. Kinds are the kinds the page holds (none is every kind); After is the place the
// page goes on from (nil is the first page); Limit is how many the page holds, 1 to MaxProblemPage. Count asks how many problems of the
// kinds there are in all, which reads them all (so a reader asks it once, on its first page).
type ProblemQuery struct {
	Kinds []string
	After *ProblemPlace
	Limit int
	Count bool
	// CountLimit stops the count after that many problems (zero counts them all): a caller that caps the total reads one more than its cap to
	// tell that more follow (ADR-0241).
	CountLimit int
}

// Validate checks the limit, the kinds and the place.
func (q ProblemQuery) Validate() error {
	if q.Limit < 1 || q.Limit > MaxProblemPage {
		return kernel.Errorf(kernel.CodeInvalidValue, "a page of the problems of a source holds 1 to %d of them, not %d", MaxProblemPage, q.Limit)
	}
	for _, k := range q.Kinds {
		if !slices.Contains(RecordProblemKinds(), k) {
			return kernel.Errorf(kernel.CodeInvalidValue, "%q is not a kind of problem: they are %v", k, RecordProblemKinds())
		}
	}
	if q.After != nil && q.After.Given < 1 {
		return kernel.Errorf(kernel.CodeInvalidValue, "a page goes on after a problem it gave, so the place has given at least one")
	}
	return nil
}

// ProblemPage is a page of the problems of a source, in their order. Next is where it ends when problems follow it (nil when none does);
// Total is how many there are in all when the query asked it, else -1. Attached says that the source is put to the KG: one that is not has
// no problem there.
type ProblemPage struct {
	Problems []RecordProblem
	Next     *ProblemPlace
	Total    int
	Attached bool
}
