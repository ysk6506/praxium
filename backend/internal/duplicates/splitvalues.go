package duplicates

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The values of the two objects of a split (ADR-0255 decision 3). The merge put the values of the absorbed object into the survivor and the sources went on reading while the
// two were one thing, so what the KG held before the merge is not what the records say now: a value changed at its source, a value a stream wrote, a record another object of
// a chain brought. The split does not restore a snapshot of those values. It gives each object the values its own records make, by the rule the ingestion makes them by, in
// the batch that gives the object back.

// ValueGroup is an object whose values are asked for and the records it is given: the records that stand under the objects of the split for which Take says yes, by the
// reference a value of the record carries as its source. A record goes to the first group that takes it.
type ValueGroup struct {
	Object graph.ObjectID
	Take   func(ref string) bool
}

// GroupValues are the values of one object the way the ingestion makes them. Made is false when it makes none (no record stands under the object, or one cannot be read), and
// the split keeps what it had.
type GroupValues struct {
	Object graph.ObjectID
	// Lines is how many records the group was given and Retirable whether a run retires the object once no record stands under it.
	Lines      int
	Retirable  bool
	Made       bool
	Name       string
	Attrs      map[int]graph.Attr
	SourceRefs []string
	MinGrade   model.Grade
}

// ValueComputer makes the values of the groups from the records that stand under the objects of under (the ids of objects).
type ValueComputer func(ctx context.Context, kg graph.KGID, under []string, groups []ValueGroup) ([]GroupValues, error)

// computed are the values of the absorbed object and of the object that holds what was merged (top) from their own records: the absorbed object takes the records it was made
// of before the merge (mine) and top the others that stand under the objects of the split. An object the computation makes no values of is in the answer with Made false.
func (j SplitJob) computed(ctx context.Context, rr, top graph.ObjectID, mine map[string]bool) (map[graph.ObjectID]GroupValues, error) {
	out := map[graph.ObjectID]GroupValues{}
	if j.Values == nil || len(j.Under) == 0 {
		return out, nil
	}
	groups := []ValueGroup{{Object: rr, Take: func(ref string) bool { return mine[ref] }}, {Object: top, Take: func(ref string) bool { return !mine[ref] }}}
	got, err := j.Values(ctx, j.KG, j.Under, groups)
	if err != nil {
		return nil, err
	}
	for _, v := range got {
		out[v.Object] = v
	}
	return out, nil
}
