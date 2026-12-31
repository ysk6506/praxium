package duplicates

// What a person does about a problem of the apply of a decision (ApplyProblem): a sentence with each kind, and with each reason of a refusal. It names no value.

const (
	fixRefused  = "Read the audit log and the last runs of the KG for the code in location, remove the cause in the sources or the definitions, and ask for a scan of the type again (POST /v1/kgs/{kg}/duplicate-scans:rescan)."
	fixValue    = "The value of the higher ranked source was kept. If the other one is right, correct it in the source or change the rank in the definitions."
	fixContradi = "The two objects hold the same strong key now. Look at the sources again: correct the key in the source that is wrong, or decide the pair is the same."
)

// refusalFixes are the sentences of the reasons a merge or a split is refused with (the location of merge_refused).
var refusalFixes = map[string]string{
	"object_frozen":          "One of the two objects has no record the computation can read, so it is neither closed nor split. Read the source that reports it again, or take the decision back.",
	"no_place":               "This KG has no record of one of the two objects, so the decision has nothing to join or keep apart here. Read the source that reports it, or take the decision back if it is gone for good.",
	"check_records":          "The records the decision was made on give none of the keys the object had then: the row may stand for another thing now, or its key was corrected. Read the candidate and decide again.",
	"graph_cardinality":      "The merged object would have more links of one type than the model allows (for example one server in two racks). Correct the link in the source that is wrong, or decide the pair is different.",
	"graph_identifier_taken": "An identifier of one of the two names a third object now. Correct the identifier in the source that is wrong, read that source again, and ask for a scan of the type again.",
	"graph_binding_missing":  "The model allows no such link for the merged object. Change the link in the source or the mapping, or decide the pair is different.",
	"graph_dangling_link":    "A link of one of the two ends at an object that is gone. Read the source of the link again, then ask for a scan of the type again.",
	"graph_batch_invalid":    "The KG changed while the decision was applied, or the two objects are of different types. Read the candidate again; if it stays blocked, take the decision back.",
	"key_origin_unclear":     "Give each key line that has no owner to one of the two objects in key_assignments of the revert.",
	RefusedRecomputeRepeated: "The job computed this merge or split again and again without it staying. Read the audit log of the KG for identity_recompute_repeated, and take the decision back or decide it again.",
	RefusedParentMerged:      "The two are children with one key under a merged parent, which makes them one object. Revert the merge of the parents first (POST /v1/kgs/{kg}/identity-events/{event_id}:revert).",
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
