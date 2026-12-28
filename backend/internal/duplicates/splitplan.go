package duplicates

import (
	"context"
	"errors"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The split of a merge as the batch the writer of the KG applies (ADR-0255 decision 3): the reverse of MergeJob.Plan. The merge put the values, the references of the records
// and the links of the absorbed object R into the survivor S; the split takes them out of it again and gives them back to R, from what the KG was before the merge and what it
// is now. It writes nothing; what it gives is the whole of the split but the lines of the identification index and the marks of the records, which the ledger does.

// SplitJob plans splits over two snapshots of the KG: Before is the state one change before the merge, Now the latest one.
type SplitJob struct {
	Reg    *model.Registry
	Before graph.Snapshot
	Now    graph.Snapshot
	// KG, Under and Values make the values of the two objects from their records (ValueComputer): Under are the objects whose records are looked at. Without Values the values
	// are the ones the KG held before the merge.
	KG     graph.KGID
	Under  []string
	Values ValueComputer
	// Earlier are the states before the earlier merges of the pair, which tell the names of the keys of lines the objects had then (see namesBefore).
	Earlier []graph.Snapshot
}

// Plan plans the split of the record rec. chain are the objects that held what the merge moved, the survivor first and then each object it was merged into since (a chain of
// merges: the survivor of the record may have been absorbed too); the last one is the live one, or the one that is not live any more (a source retired it).
func (j SplitJob) Plan(ctx context.Context, rec MergeRecord, chain []graph.ObjectID) (graph.Batch, error) {
	p, err := j.PlanSplit(ctx, rec, chain)
	return p.Batch, err
}

// SplitPlan is the batch of a split and what the plan found out besides it: Ghost says the absorbed object comes back with no record under it (its records stand under other
// objects now: a key of its record changed while it was merged, and the record made an object of its own) and a run retires such an object, so the split retires it again (ADR-0255
// decision 3).
type SplitPlan struct {
	Batch graph.Batch
	Ghost bool
	// Moves are the links the records stand under that change: the records of the absorbed object that stood under the links of the survivor stand under the links it gets back
	// (LinkMove).
	Moves []LinkMove
}

// LinkMove says that the records named by Refs (all the records that stand under Old when Refs is empty) stand under the link New now, where they stood under the link Old (the
// reference a record keeps of the link it makes is its number, which a merge and a split change with the link).
type LinkMove struct {
	Old, New graph.LinkID
	Refs     []string
}

// PlanSplit is Plan with what it found out.
func (j SplitJob) PlanSplit(ctx context.Context, rec MergeRecord, chain []graph.ObjectID) (SplitPlan, error) {
	return j.plan(ctx, rec, chain)
}

// splitSides are what a split is about: the absorbed object and the survivor, the object that is the end of the chain, what the absorbed object was before the merge and the
// references of the records it was made of.
type splitSides struct {
	rr, s, top graph.ObjectID
	chain      []graph.ObjectID
	before     graph.ObjectRow
	ot         model.ObjectType
	mine       map[string]bool
}

func (j SplitJob) sides(ctx context.Context, rec MergeRecord, chain []graph.ObjectID) (splitSides, error) {
	rr, err := kernel.ParseID[graph.ObjectKind](rec.Absorbed)
	if err != nil {
		return splitSides{}, err
	}
	s, err := kernel.ParseID[graph.ObjectKind](rec.Survivor)
	if err != nil {
		return splitSides{}, err
	}
	if len(chain) == 0 {
		chain = []graph.ObjectID{s}
	}
	before, ok, err := j.Before.Object(ctx, rr)
	if err != nil || !ok {
		return splitSides{}, kernel.Errorf(graph.CodeBatchInvalid, "the absorbed object %s is not in the state before the merge", rec.Absorbed)
	}
	ot, ok := j.Reg.ObjectTypeByNo(before.TypeNo)
	if !ok {
		return splitSides{}, kernel.Errorf(graph.CodeBatchInvalid, "the absorbed object has an unknown type number %d", before.TypeNo)
	}
	return splitSides{rr: rr, s: s, top: chain[len(chain)-1], chain: chain, before: before, ot: ot, mine: refsOf(before)}, nil
}

// back is the absorbed object as it comes back: the values its records make now, or when they make none the ones it had before the merge.
func (c splitSides) back(rec MergeRecord, made map[graph.ObjectID]GroupValues) graph.Batch {
	up := graph.ObjectUpsert{Type: c.ot.ID, Existing: c.rr, Revive: true, Name: c.before.Name, Attrs: c.before.Attrs, SourceRefs: c.before.SourceRefs, MinGrade: c.before.MinGrade}
	if v, ok := made[c.rr]; ok && v.Made {
		up.Name, up.Attrs, up.SourceRefs, up.MinGrade = v.Name, v.Attrs, v.SourceRefs, v.MinGrade
	}
	return graph.Batch{Kind: graph.BatchMerge, EventRef: "duplicates/split/" + rec.Absorbed, Objects: []graph.ObjectUpsert{up},
		Events: []graph.IdentityEvent{{Kind: graph.EventSplit, Retired: c.rr, Into: c.s}}}
}

func (j SplitJob) plan(ctx context.Context, rec MergeRecord, chain []graph.ObjectID) (SplitPlan, error) {
	c, err := j.sides(ctx, rec, chain)
	if err != nil {
		return SplitPlan{}, err
	}
	made, err := j.computed(ctx, c.rr, c.top, c.mine)
	if err != nil {
		return SplitPlan{}, err
	}
	b := c.back(rec, made)
	if up, changed, err := j.survivorWithout(ctx, c, made); err != nil {
		return SplitPlan{Batch: b}, err
	} else if changed {
		b.Objects = append(b.Objects, up)
	}
	moves, err := j.links(ctx, &b, c.rr, c.top, c.mine)
	if err != nil {
		return SplitPlan{Batch: b}, err
	}
	live, err := j.liveOf(ctx, c.chain)
	if err != nil {
		return SplitPlan{Batch: b}, err
	}
	if b.Identifiers, err = identifierWrites(rec, live); err != nil {
		return SplitPlan{Batch: b}, err
	}
	v, asked := made[c.rr]
	return SplitPlan{Batch: b, Moves: moves, Ghost: asked && !v.Made && v.Lines == 0 && v.Retirable && len(c.mine) > 0}, nil
}

// identifierWrites close the identifiers the merge moved on the objects that hold them. None is opened on the absorbed object from what the merge kept: the computing of
// the range gives each object the identifiers its records claim now (ADR-0265), and an identifier a record claimed then may name another object by now.
func identifierWrites(rec MergeRecord, chain []graph.ObjectID) ([]graph.IdentifierWrite, error) {
	var out []graph.IdentifierWrite
	for _, id := range rec.Identifiers {
		scheme, err := kernel.ParseID[model.IdentifierSchemeKind](id.Scheme)
		if err != nil {
			return nil, err
		}
		for _, holder := range chain {
			out = append(out, graph.IdentifierWrite{Object: holder, Scheme: scheme, Value: id.Value, Scope: id.Scope, Close: true})
		}
	}
	return out, nil
}

// liveOf are the objects of the chain that are live now (a survivor that was merged into another object has nothing left to close).
func (j SplitJob) liveOf(ctx context.Context, chain []graph.ObjectID) ([]graph.ObjectID, error) {
	var out []graph.ObjectID
	for _, id := range chain {
		row, ok, err := j.Now.Object(ctx, id)
		if err != nil {
			return nil, err
		}
		if ok && row.SeqTo == 0 {
			out = append(out, id)
		}
	}
	return out, nil
}

// ErrOriginUnclear says a key line that was made while the two objects were one thing cannot be told to belong to the absorbed side or to the survivor's: the split is refused
// (ADR-0255 decision 4).
var ErrOriginUnclear = errors.New("a key line made while the objects were merged cannot be attributed to one side")

// SplitSide is what says whose a record or a key line is on one side of a split: the sources the records of the side come from and the keys (by the signature of the name and the
// value, in hexadecimal) the values of those records make.
type SplitSide struct {
	Sources map[string]bool
	Keys    map[string]string
}

// SplitOrigin tells the two sides of a split apart: the absorbed object's records and everything else the survivor holds.
type SplitOrigin struct {
	Absorbed, Survivor SplitSide
	// Names are the names of the keys the values of the object make, by the signature of each (hexadecimal): what tells a person the name of a key line.
	Names map[string]string
}

// KeyHasher gives the signature (in hexadecimal) of a key by its name and value, as the identification makes it; false when the identification does not find it by its name.
type KeyHasher func(name, value string) (string, bool)

// Origin says whose the records are on both sides of the split of rec, by the sources they come from and by the keys their values make. The absorbed side is the records the
// absorbed object had before the merge; the survivor's is every other record the object that holds them has now (a source reads the same record over again, so the record of a
// value is known by its reference, not by the value).
func (j SplitJob) Origin(ctx context.Context, rec MergeRecord, chain []graph.ObjectID, hash KeyHasher) (SplitOrigin, error) {
	var out SplitOrigin
	rr, err := kernel.ParseID[graph.ObjectKind](rec.Absorbed)
	if err != nil || len(chain) == 0 {
		return out, err
	}
	before, ok, err := j.Before.Object(ctx, rr)
	if err != nil || !ok {
		return out, err
	}
	now, ok, err := j.Now.Object(ctx, chain[len(chain)-1])
	if err != nil || !ok || now.SeqTo != 0 {
		return out, err
	}
	mine := refsOf(before)
	theirs := map[string]bool{}
	for ref := range refsOf(now) {
		if !mine[ref] {
			theirs[ref] = true
		}
	}
	out.Absorbed.Sources, out.Survivor.Sources = sourcesOf(mine), sourcesOf(theirs)
	if out, err = j.keysOfSides(ctx, now, mine, theirs, hash, out); err != nil {
		return out, err
	}
	return j.namesBefore(ctx, rec, hash, out)
}

// keysOfSides adds to the origin the keys the values of each side make and the names of all the keys of the object.
func (j SplitJob) keysOfSides(ctx context.Context, now graph.ObjectRow, mine, theirs map[string]bool, hash KeyHasher, out SplitOrigin) (SplitOrigin, error) {
	var err error
	for _, side := range []struct {
		to   *map[string]string
		refs map[string]bool
	}{{&out.Absorbed.Keys, mine}, {&out.Survivor.Keys, theirs}, {&out.Names, nil}} {
		if *side.to, err = j.keysOf(ctx, j.Now, now, side.refs, hash); err != nil {
			return out, err
		}
	}
	return out, nil
}

// namesBefore adds to the names of the keys the keys the two objects held before the merge: the lines they had then stay in the index when a source has changed the value since,
// and no value of now makes them.
func (j SplitJob) namesBefore(ctx context.Context, rec MergeRecord, hash KeyHasher, out SplitOrigin) (SplitOrigin, error) {
	for _, snap := range append([]graph.Snapshot{j.Before}, j.Earlier...) {
		var err error
		if out, err = j.namesIn(ctx, snap, rec, hash, out); err != nil {
			return out, err
		}
	}
	return out, nil
}

// namesIn adds the names of the keys the two objects held in a state.
func (j SplitJob) namesIn(ctx context.Context, snap graph.Snapshot, rec MergeRecord, hash KeyHasher, out SplitOrigin) (SplitOrigin, error) {
	for _, id := range []string{rec.Absorbed, rec.Survivor} {
		oid, err := kernel.ParseID[graph.ObjectKind](id)
		if err != nil {
			continue
		}
		row, ok, err := snap.Object(ctx, oid)
		if err != nil {
			return out, err
		}
		if !ok {
			continue
		}
		names, err := j.keysOf(ctx, snap, row, nil, hash)
		if err != nil {
			return out, err
		}
		for h, name := range names {
			if _, have := out.Names[h]; !have {
				out.Names[h] = name
			}
		}
	}
	return out, nil
}

// keysOf are the keys (by signature, with the name of each) the values of an object that came from the given records make; with no records, the keys of all its values.
func (j SplitJob) keysOf(ctx context.Context, snap graph.Snapshot, now graph.ObjectRow, refs map[string]bool, hash KeyHasher) (map[string]string, error) {
	out := map[string]string{}
	ot, ok := j.Reg.ObjectTypeByNo(now.TypeNo)
	if !ok {
		return out, nil
	}
	judge, ok := j.Reg.IdentityJudgeOf(ot.ID)
	if !ok {
		return out, nil
	}
	row := now
	if refs != nil {
		row.Attrs = map[int]graph.Attr{}
		for no, a := range now.Attrs {
			if refs[a.SourceRef] {
				row.Attrs[no] = a
			}
		}
	}
	f, err := NewFacts(j.Reg, snap).Of(ctx, judge, row)
	if err != nil {
		return out, err
	}
	for name, values := range f.Keys {
		for _, v := range values {
			if h, ok := hash(name, v); ok {
				out[h] = name
			}
		}
	}
	return out, nil
}

// sourcesOf are the sources (the first part of a reference) of the records.
func sourcesOf(refs map[string]bool) map[string]bool {
	out := map[string]bool{}
	for ref := range refs {
		out[strings.SplitN(ref, "/", 2)[0]] = true
	}
	return out
}
