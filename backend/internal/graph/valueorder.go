package graph

import "strings"

// The order in which the values of one attribute of an object are chosen from, whoever chooses: a run that computes the object from its records (ingest.ObjectComputer) and a merge
// of two objects that were decided to be one (the same run, ADR-0266) both ask OrderValues, so that the same values given in the same places are chosen in the same way (ADR-0148
// decision 3, ADR-0264). The first value of the order is the one the object keeps.

// ValueStep is the step of the order at which two values are told apart, in the order the steps are looked at.
type ValueStep int

// The steps of the order. StepSame says the two are of the same record, feed and column (one value).
const (
	StepSame ValueStep = iota
	// StepAttrRank is the rank of the attribute in the mappings.
	StepAttrRank
	// StepPlace is the place of the source in the order of the sources (its rank, then its id).
	StepPlace
	// StepOpened is, within one source, the record that was opened last.
	StepOpened
	// StepFeed, StepDataset, StepKey and StepColumn are, within one source and one time of opening, the feed, the dataset, the natural key and the column.
	StepFeed
	StepDataset
	StepKey
	StepColumn
)

// ValueSeat is what orders a value among the others of its attribute. Place is the position of its source in the order of the sources (the lower is first; two sources never
// have one place). A field the chooser does not know is left zero for every value alike, and the order goes on to the next step.
type ValueSeat struct {
	AttrRank  int
	Place     int
	OpenedSeq int64
	Feed      int
	DatasetNo int64
	Key       string
	Column    string
}

// OrderValues tells the first step of the order at which the two values differ, and whether a is before b there (never at StepSame): the lowest rank of the attribute, then
// the source that is first in the order of the sources, then within one source the record that was opened last (the larger OpenedSeq), then the feed and the dataset by their
// numbers, then the natural key by its bytes, then the column. The order is total, so the value chosen does not depend on the order the values were read in.
func OrderValues(a, b ValueSeat) (ValueStep, bool) {
	switch {
	case a.AttrRank != b.AttrRank:
		return StepAttrRank, a.AttrRank < b.AttrRank
	case a.Place != b.Place:
		return StepPlace, a.Place < b.Place
	case a.OpenedSeq != b.OpenedSeq:
		return StepOpened, a.OpenedSeq > b.OpenedSeq
	case a.Feed != b.Feed:
		return StepFeed, a.Feed < b.Feed
	case a.DatasetNo != b.DatasetNo:
		return StepDataset, a.DatasetNo < b.DatasetNo
	case a.Key != b.Key:
		return StepKey, strings.Compare(a.Key, b.Key) < 0
	case a.Column != b.Column:
		return StepColumn, a.Column < b.Column
	}
	return StepSame, false
}
