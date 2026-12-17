package duplicates

import (
	"context"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Index finds the objects that have a value, so that the scan reads the few objects that share a value with a changed one and not the whole KG.
// An adapter answers from the indexes of the database; SnapshotIndex does it for a small KG and for the tests.
type Index interface {
	// Find lists up to limit objects of the type (and of its subtypes) that have the value for the fact key, in the order of the ids. A key of a line
	// is asked as KeyFact(name), a sign as SignFact(id).
	Find(ctx context.Context, typeID model.ObjectTypeID, fact, value string, limit int) ([]graph.ObjectID, error)
}

// KeyFact is the name a key of an equivalence line is asked by.
func KeyFact(name string) string { return "k:" + name }

// SignFact is the name a sign of evidence is asked by.
func SignFact(id string) string { return "e:" + id }

// SnapshotIndex is the index made by reading a whole snapshot once.
type SnapshotIndex struct {
	byValue map[string][]graph.ObjectID
}

// BuildSnapshotIndex reads every object of the types that have a judge and indexes their facts.
func BuildSnapshotIndex(ctx context.Context, reg *model.Registry, snap graph.Snapshot) (*SnapshotIndex, error) {
	ix := &SnapshotIndex{byValue: map[string][]graph.ObjectID{}}
	facts := NewFacts(reg, snap)
	var after graph.ObjectID
	for {
		rows, err := snap.ScanObjects(ctx, after, 1000)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			after = row.ID
			if row.SeqTo != 0 {
				continue
			}
			if err := ix.add(ctx, reg, facts, row); err != nil {
				return nil, err
			}
		}
		if len(rows) < 1000 {
			return ix, nil
		}
	}
}

func (ix *SnapshotIndex) add(ctx context.Context, reg *model.Registry, facts *Facts, row graph.ObjectRow) error {
	ot, ok := reg.ObjectTypeByNo(row.TypeNo)
	if !ok {
		return nil
	}
	j, ok := reg.IdentityJudgeOf(ot.ID)
	if !ok {
		return nil
	}
	f, err := facts.Of(ctx, j, row)
	if err != nil {
		return err
	}
	for k, vals := range f.Keys {
		for _, v := range vals {
			ix.put(ot.ID, KeyFact(k), v, row.ID)
		}
	}
	for k, vals := range f.Evidence {
		for _, v := range vals {
			ix.put(ot.ID, SignFact(k), v, row.ID)
		}
	}
	return nil
}

func (ix *SnapshotIndex) put(t model.ObjectTypeID, fact, value string, id graph.ObjectID) {
	k := t.String() + "\x00" + fact + "\x00" + value
	ix.byValue[k] = append(ix.byValue[k], id)
}

// Find implements Index. The reference index knows the type of an object by the type it was made for, so a subtype is not folded in.
func (ix *SnapshotIndex) Find(_ context.Context, typeID model.ObjectTypeID, fact, value string, limit int) ([]graph.ObjectID, error) {
	ids := ix.byValue[strings.Join([]string{typeID.String(), fact, value}, "\x00")]
	if limit > 0 && len(ids) > limit {
		ids = ids[:limit]
	}
	return append([]graph.ObjectID(nil), ids...), nil
}
