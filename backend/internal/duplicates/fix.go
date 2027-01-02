package duplicates

// What a person does about a problem of a decision (ApplyProblem): a sentence with each kind, and with each reason of a refusal. It names no value.

const (
	fixRefused  = "Read the audit log and the last runs of the KG for the code in location, remove the cause in the sources or the definitions, and ask for a scan of the type again (POST /v1/kgs/{kg}/duplicate-scans:rescan)."
	fixValue    = "The value of the higher ranked source was kept. If the other one is right, correct it in the source or change the rank in the definitions."
	fixContradi = "The two objects hold the same strong key now. Look at the sources again: correct the key in the source that is wrong, or decide the pair is the same."
)

// refusalFixes are the sentences of the reasons a decision is refused with (the location of merge_refused).
var refusalFixes = map[string]string{
	"object_frozen":     "One of the two objects has no record the computation can read, so it is neither closed nor split. Read the source that reports it again, or take the decision back.",
	"no_place":          "This KG has no record of one of the two objects, so the decision has nothing to join or keep apart here. Read the source that reports it, or take the decision back if it is gone for good.",
	"check_records":     "The records the decision was made on give none of the keys the object had then: the row may stand for another thing now, or its key was corrected. Read the candidate and decide again.",
	RefusedParentMerged: "The two are children with one key under a merged parent, which makes them one object. Revert the merge of the parents first (POST /v1/kgs/{kg}/identity-events/{event_id}:revert).",
}

// FixOf is the sentence of what to do about a problem.
func FixOf(p ApplyProblem) string {
	switch p.Kind {
	case ProblemMergeValueDiffers:
		return fixValue
	case ProblemDecisionContradicts:
		return fixContradi
	}
	if s, ok := refusalFixes[p.Location]; ok {
		return s
	}
	return fixRefused
}
