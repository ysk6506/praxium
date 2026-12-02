package ingest

import (
	"fmt"
	"strings"
)

// What decided between two values of one attribute of an object (ADR-0148 decision 10, ADR-0154): the step of the order of the values at
// which they are told apart. The order (valueBefore) and what a person is told (the sentence of a source_conflict, the counts of the
// report) are read from the one function below, so that the two cannot say different things.

// valueStep is a step of the order of the values, in the order the steps are looked at.
type valueStep int

const (
	// stepSame: the two are of the same record, feed and column (one value).
	stepSame valueStep = iota
	// stepAttrRank: the rank of the attribute in the mappings.
	stepAttrRank
	// stepPlace: the place of the source in the order of the sources (its rank, then its id).
	stepPlace
	// stepOpened: within one source, the record that was opened last.
	stepOpened
	// stepFeed, stepDataset, stepKey and stepColumn: within one source and one time of opening, the feed, the dataset, the natural key
	// and the column.
	stepFeed
	stepDataset
	stepKey
	stepColumn
)

// valueOrder tells the first step of the order at which the two values differ, and whether a is before b there (never at stepSame).
func valueOrder(a, b *valueLine) (valueStep, bool) {
	switch {
	case a.rank != b.rank:
		return stepAttrRank, a.rank < b.rank
	case a.place != b.place:
		return stepPlace, a.place < b.place
	case a.openedSeq != b.openedSeq:
		return stepOpened, a.openedSeq > b.openedSeq
	case a.feed != b.feed:
		return stepFeed, a.feed < b.feed
	case a.datasetNo != b.datasetNo:
		return stepDataset, a.datasetNo < b.datasetNo
	case a.key != b.key:
		return stepKey, strings.Compare(a.key, b.key) < 0
	case a.column != b.column:
		return stepColumn, a.column < b.column
	}
	return stepSame, false
}

// What decided why a value lost, as the sentence of its source_conflict names it.
const (
	decidedAttrRank   = "attribute_rank"
	decidedSourceRank = "source_rank"
	decidedSourceID   = "source_id"
	decidedLater      = "later_record"
	decidedSameSource = "same_source_order"
)

// decidedBy is what decided that won is before lost: the rank of the attribute, the rank of the source, the id of the source (the two
// sources have one rank), the later record of one source, or (one source, records opened at one time) the order of its feeds, datasets,
// keys and columns. Two places differ by the rank of the source or, when the ranks are the same, by the id (sourcePlaces).
func decidedBy(won, lost *valueLine) string {
	step, _ := valueOrder(won, lost)
	switch step {
	case stepAttrRank:
		return decidedAttrRank
	case stepPlace:
		if won.srcRank != lost.srcRank {
			return decidedSourceRank
		}
		return decidedSourceID
	case stepOpened:
		return decidedLater
	}
	return decidedSameSource
}

// decidedText is the end of the sentence of a value that lost: what decided, with the ranks and the ids it was decided by. It holds no
// value of the source: the ranks are the definitions' and the ids are the ids of the sources.
func decidedText(won, lost *valueLine) string {
	switch decidedBy(won, lost) {
	case decidedAttrRank:
		return fmt.Sprintf("decided by the rank of the attribute (%d before %d)", won.rank, lost.rank)
	case decidedSourceRank:
		return fmt.Sprintf("decided by the rank of the source (%s of rank %d before %s of rank %d)", won.srcID, won.srcRank, lost.srcID, lost.srcRank)
	case decidedSourceID:
		return fmt.Sprintf("decided by the ids of the sources, whose ranks are the same (%d): %s before %s; give the sources ranks to decide it",
			won.srcRank, won.srcID, lost.srcID)
	case decidedLater:
		return fmt.Sprintf("decided by the later record of the same source %s", won.srcID)
	}
	return fmt.Sprintf("decided by the order of the feeds, datasets and keys of the same source %s (both records were opened at once)", won.srcID)
}

// sharedAttrs counts the attributes of an object that two sources or more gave a value (multi) and, of them, the ones whose value was
// decided between the sources by the ids of the sources, their ranks being the same (byID).
type sharedAttrs struct {
	multi, byID int
}

// sharedOf counts the attributes of the chosen values. Between the sources, an attribute is decided at the step at which its winner and the
// first value of another source (the one that would win were the winner's source not there) differ; values of the same text count too,
// since the order decided which source's value the object keeps.
func sharedOf(ch *chosen, byAttr map[int][]*valueLine) sharedAttrs {
	var out sharedAttrs
	for _, no := range ch.nos {
		win := ch.winners[no]
		for _, l := range byAttr[no][1:] {
			if l.srcNo == win.srcNo {
				continue
			}
			out.multi++
			if decidedBy(win, l) == decidedSourceID {
				out.byID++
			}
			break
		}
	}
	return out
}
