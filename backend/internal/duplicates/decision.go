package duplicates

// The decisions of the definitions about pairs, and what the computation of a KG says came of one (ADR-0266): the identification of a run computes which records are one
// object from the records and the decisions, and writes for each decided pair how it went. Nothing here changes a KG.

// The states of the application of a decision, as a person reads them of the candidate.
const (
	ApplyApplied = "applied"
	// ApplyRunning is a decision the KG has not been computed under yet.
	ApplyRunning      = "applying"
	ApplyBlocked      = "blocked"
	ApplyContradicted = "decision_contradicted"
)

// The kinds of problem the computation reports of a pair.
const (
	ProblemMergeValueDiffers   = "merge_value_differs"
	ProblemDecisionContradicts = "decision_contradicted"
	ProblemMergeRefused        = "merge_refused"
)

// RefusedParentMerged is the reason (the place of merge_refused) a decision of different about two children is refused with while their parents are one object.
const RefusedParentMerged = "parent_merged"

// ApplyProblem is a thing the computation found, as a place and a grade, never a value.
type ApplyProblem struct {
	Kind     string `json:"kind"`
	Location string `json:"location"`
	Grade    string `json:"grade,omitempty"`
}

// ApplyView is how far the application of a pair is, as the read of a candidate tells it.
type ApplyView struct {
	State    string
	Problems []ApplyProblem
}

// Decision is a row of the exceptions of a type at the head of the definitions.
type Decision struct {
	TypeID, TypeName string
	// Set is the number of the set of the definitions the row was read from; it is what the audit says of where the decision came from.
	Set int
	Row ExceptionRow
}
