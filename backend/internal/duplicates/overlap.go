package duplicates

import (
	"context"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The overlaps of a trial (ADR-0242 decision 6): an object a trial's run would make that the KG does not have is judged, by the same judge and the same lookup by value
// the scan uses, against the objects the KG already has that the trial's own source did not make alone. The result is a warning kept with the trial; nothing is merged.

// NewObject is an object a trial's run would make: the id it would get, what it holds, and the identifiers it would claim.
type NewObject struct {
	Row    graph.ObjectRow
	Idents []graph.IdentifierRecord
}

// Existing is the objects the KG has now: the lookup by value of the scan, and the rows and the identifiers of the objects it finds.
type Existing interface {
	Index
	Rows(ctx context.Context, ids []graph.ObjectID) (map[graph.ObjectID]graph.ObjectRow, error)
	Identifiers(ctx context.Context, ids []graph.ObjectID) (map[graph.ObjectID][]graph.IdentifierRecord, error)
}

// Overlap is an object of the KG that a new object of the trial may be the same as.
type Overlap struct {
	// Type is the name of the object type of the two objects.
	Type      string
	TrialRef  string
	Existing  graph.ObjectID
	Name      string
	Verdict   string
	Score     float64
	Evidence  []string
	SourceIDs []string
}

// Overlaps judges each new object against the objects of the KG that share a value with it. own is the source the trial is of: an object that only that source made
// is left out, as it is the source's own earlier work and not an overlap with another source. The list is the likeliest first, then by the ref of the new object and the
// id of the existing one, so the same trial gives the same list. maxBlock is how many objects may share a value before the value says nothing (the scan's limit).
func Overlaps(ctx context.Context, reg *model.Registry, ex Existing, own string, news []NewObject, maxBlock int) ([]Overlap, error) {
	mine := map[graph.ObjectID][]graph.IdentifierRecord{}
	for _, n := range news {
		mine[n.Row.ID] = n.Idents
	}
	r := &overlapRun{reg: reg, ex: ex, own: own, s: &Scanner{Reg: reg, Index: ex}, pc: &pass{opts: Options{MaxBlock: maxBlock}.fill(), res: &PassResult{}},
		mine: NewFactsWith(reg, func(_ context.Context, id graph.ObjectID) ([]graph.IdentifierRecord, error) { return mine[id], nil })}
	var out []Overlap
	for _, n := range news {
		found, err := r.of(ctx, n)
		if err != nil {
			return nil, err
		}
		out = append(out, found...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].TrialRef != out[j].TrialRef {
			return out[i].TrialRef < out[j].TrialRef
		}
		return out[i].Existing.String() < out[j].Existing.String()
	})
	return out, nil
}

// overlapRun is what the judgement of the new objects of one trial shares: the scan's lookup, the facts of the new objects, and the source the trial is of.
type overlapRun struct {
	reg  *model.Registry
	ex   Existing
	own  string
	s    *Scanner
	pc   *pass
	mine *Facts
}

// of judges one new object against the objects that share a value with it.
func (r *overlapRun) of(ctx context.Context, n NewObject) ([]Overlap, error) {
	ot, ok := r.reg.ObjectTypeByNo(n.Row.TypeNo)
	if !ok {
		return nil, nil
	}
	j, ok := r.reg.IdentityJudgeOf(ot.ID)
	if !ok {
		return nil, nil
	}
	mine, err := r.mine.Of(ctx, j, n.Row)
	if err != nil {
		return nil, err
	}
	ids, err := r.s.sharing(ctx, r.pc, j, mine, n.Row.ID)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	return r.judgeShared(ctx, n, ot, j, mine, ids)
}

// judgeShared judges a new object against the objects of the KG that share a value with it.
func (r *overlapRun) judgeShared(ctx context.Context, n NewObject, ot model.ObjectType, j model.IdentityJudge, mine model.IdentityFacts, ids []graph.ObjectID) ([]Overlap, error) {
	rows, err := r.ex.Rows(ctx, ids)
	if err != nil {
		return nil, err
	}
	idents, err := r.ex.Identifiers(ctx, ids)
	if err != nil {
		return nil, err
	}
	theirFacts := NewFactsWith(r.reg, func(_ context.Context, id graph.ObjectID) ([]graph.IdentifierRecord, error) { return idents[id], nil })
	var out []Overlap
	for _, id := range ids {
		row, ok := rows[id]
		if !ok || onlyMadeBy(row.SourceRefs, r.own) {
			continue
		}
		theirs, err := theirFacts.Of(ctx, j, row)
		if err != nil {
			return nil, err
		}
		v := j.Judge(mine, theirs)
		if v.Kind != model.VerdictSame && v.Kind != model.VerdictPossiblySame {
			continue
		}
		out = append(out, Overlap{Type: ot.Name, TrialRef: n.Row.ID.String(), Existing: id, Name: row.Name, Verdict: v.Kind, Score: v.Score, Evidence: v.Matched,
			SourceIDs: SourcesOf(row.SourceRefs)})
	}
	return out, nil
}

// onlyMadeBy says whether every reference of the object is of the one source: an object that has none is of no source and is kept.
func onlyMadeBy(refs []string, source string) bool {
	sources := SourcesOf(refs)
	if len(sources) == 0 {
		return false
	}
	for _, s := range sources {
		if s != source {
			return false
		}
	}
	return true
}
