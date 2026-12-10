package graph

import "context"

// QualityCounter is an optional capability of a Snapshot: the counts the quality of a KG is made of (observe.Measure, ADR-0219), counted by the store where the
// rows are, so that the reader needs memory for the types and attributes of the KG and not for its objects. A store that keeps its rows in a database
// implements it with aggregates; one that keeps them in memory has no use for it, and the measure reads such a snapshot page by page.
//
// The counts are of the state the snapshot shows, the objects with a row valid in it. A store that cannot count a state that is not the newest one (the
// head is being written: the change numbers that are read are behind the ones that are applied) says so with ok false, and the count is made when it is not.
type QualityCounter interface {
	QualityCounts(ctx context.Context) (counts []TypeQuality, ok bool, err error)
}

// TypeQuality is the counts of one object type: how many objects it has, how many have no link at either end (orphans), how many repeat the name of another
// one of the type, ignoring case (duplicates: the objects with a name minus the names), and the attributes the rows hold.
type TypeQuality struct {
	TypeNo     int
	Objects    int64
	Orphans    int64
	Duplicates int64
	Attrs      map[int]AttrQuality
}

// AttrQuality is the counts of one attribute of a type: the objects that hold a value of it, and of those how many are a fact and how many an assumption.
type AttrQuality struct {
	Present, Fact, Assumed int64
}
