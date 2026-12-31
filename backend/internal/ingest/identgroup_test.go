package ingest

import (
	"slices"
	"testing"
)

func grpKey(n byte, method, natural string) GroupKey {
	return GroupKey{Sig: KeyHash{n}, Ord: int(n), Stage: int(n), Method: method, Strong: true, Natural: natural}
}

func grpIDs(res GroupResult) []string {
	var out []string
	for _, g := range res.Groups {
		out = append(out, g.ID)
	}
	return out
}

// The record r1 is under the object y and kept its key, but a decision says that the key r1 gives now is of x, and x and y are two things. The group of r1 does not take the
// id of y although it is the object its record is under (ADR-0266 decision 3).
//
// [REQ-2051]
func TestComputeGroupsASideOfDifferentDoesNotTakeTheOtherID(t *testing.T) {
	records := []GroupRecord{
		{ID: "r1", Keys: []GroupKey{grpKey(1, "s", "x")}, Current: "y", Kept: true},
		{ID: "r2", Keys: []GroupKey{grpKey(2, "s", "n2")}},
	}
	rows := []GroupDecision{{Sides: [2]GroupSide{{ID: "x"}, {ID: "y", Records: []string{"r2"}}}, Survivor: "x"}}
	objects := map[string]GroupObject{"x": {From: 1}, "y": {From: 2, Open: true}}
	if got := grpIDs(ComputeGroups(records, rows, objects)); !slices.Equal(got, []string{"x", "n2"}) {
		t.Errorf("ids %v, want the closed id of the group's own key and not the id of the other side", got)
	}
	if got := grpIDs(ComputeGroups(records, nil, objects)); !slices.Equal(got, []string{"y", "n2"}) {
		t.Errorf("without the decision ids %v, want the object the record is under", got)
	}
}

// A KG that has neither object of a decision of same makes the one object with the id of a key of the side that stays, although the other side's key comes first in the
// order of the keys (ADR-0266 decision 4).
//
// [REQ-2043]
func TestComputeGroupsAnewObjectTakesTheKeyOfTheSideThatStays(t *testing.T) {
	records := []GroupRecord{{ID: "r1", Keys: []GroupKey{grpKey(1, "s", "n1")}}, {ID: "r2", Keys: []GroupKey{grpKey(2, "s", "n2")}}}
	rows := []GroupDecision{{Sides: [2]GroupSide{{ID: "stays", Keys: []KeyHash{{2}}}, {ID: "other", Keys: []KeyHash{{1}}}}, Same: true, Survivor: "stays"}}
	if got := grpIDs(ComputeGroups(records, rows, nil)); !slices.Equal(got, []string{"n2"}) {
		t.Errorf("ids %v, want the id of the key of the side that stays", got)
	}
}
