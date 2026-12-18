package graph

import "testing"

// The order of the values of one attribute is total and does not depend on which of two values is asked first (ADR-0148 decision 3, ADR-0264): every step decides alone when the
// steps before it tie, and a field nobody knows (zero for both) goes on to the next step.
//
// [REQ-1995]
func TestOrderValuesLooksAtTheStepsInOrderAndNeverAtTheOrderTheValuesAreAskedIn(t *testing.T) {
	base := ValueSeat{AttrRank: 1, Place: 1, OpenedSeq: 5, Feed: 2, DatasetNo: 3, Key: "k2", Column: "c2"}
	cases := []struct {
		name   string
		first  ValueSeat // the one that must come first
		second ValueSeat
		step   ValueStep
	}{
		{"the rank of the attribute", ValueSeat{AttrRank: 0, Place: 9, OpenedSeq: 1, Feed: 9, DatasetNo: 9, Key: "z", Column: "z"}, base, StepAttrRank},
		{"the place of the source", ValueSeat{AttrRank: 1, Place: 0, OpenedSeq: 1, Feed: 9, DatasetNo: 9, Key: "z", Column: "z"}, base, StepPlace},
		{"the record opened last", ValueSeat{AttrRank: 1, Place: 1, OpenedSeq: 6, Feed: 9, DatasetNo: 9, Key: "z", Column: "z"}, base, StepOpened},
		{"the feed", ValueSeat{AttrRank: 1, Place: 1, OpenedSeq: 5, Feed: 1, DatasetNo: 9, Key: "z", Column: "z"}, base, StepFeed},
		{"the dataset", ValueSeat{AttrRank: 1, Place: 1, OpenedSeq: 5, Feed: 2, DatasetNo: 2, Key: "z", Column: "z"}, base, StepDataset},
		{"the key", ValueSeat{AttrRank: 1, Place: 1, OpenedSeq: 5, Feed: 2, DatasetNo: 3, Key: "k1", Column: "z"}, base, StepKey},
		{"the column", ValueSeat{AttrRank: 1, Place: 1, OpenedSeq: 5, Feed: 2, DatasetNo: 3, Key: "k2", Column: "c1"}, base, StepColumn},
	}
	for _, c := range cases {
		step, before := OrderValues(c.first, c.second)
		back, backBefore := OrderValues(c.second, c.first)
		if step != c.step || !before || back != c.step || backBefore {
			t.Errorf("%s: asked one way %v %v, the other way %v %v, want the step %v with the first value first", c.name, step, before, back, backBefore, c.step)
		}
	}
	if step, before := OrderValues(base, base); step != StepSame || before {
		t.Errorf("the same value is told apart from itself: %v %v", step, before)
	}
	// two records of one source and one rank that nobody knows the opening of: the key decides
	a, b := ValueSeat{Key: "src/ds/1"}, ValueSeat{Key: "src/ds/2"}
	if step, before := OrderValues(a, b); step != StepKey || !before {
		t.Errorf("two records that tie but for their keys: %v %v", step, before)
	}
}
