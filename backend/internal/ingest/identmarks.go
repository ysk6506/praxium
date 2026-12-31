package ingest

// What the decisions of people say of the ids of the groups (ADR-0266 decisions 3 and 4), apart from the choosing of the ids: the database chooses them
// (pgingest/identify_assign.go) from these and from the memory of the records and the objects.

// GroupMark is what the decisions say of one group.
type GroupMark struct {
	// Roots are the survivors of the trees of same that have a key in the group and are objects of the KG.
	Roots []string
	// Banned are the objects of the other side of a decision of different: the group does not take their ids.
	Banned []string
	// First is the key of a survivor that stands in the group, which a new id is made of before the other keys (HasFirst says that there is one).
	First    KeyHash
	HasFirst bool
}

// DecisionMarks are the marks of the groups ComputeGroups makes of the same input, in the order of its groups.
func DecisionMarks(records []GroupRecord, rows []GroupDecision, objects map[string]GroupObject) []GroupMark {
	_, w, _, _ := joinGroups(records, rows)
	a := newGroupAssign(w, objects)
	out := make([]GroupMark, len(a.groups))
	for i := range out {
		out[i].Roots = a.roots(i)
		for id := range a.banned[i] {
			out[i].Banned = append(out[i].Banned, id)
		}
		if k, ok := a.survivorKey(i); ok {
			out[i].First, out[i].HasFirst = k.Sig, true
		}
	}
	return out
}
