package duplicates

import (
	"context"
	"errors"
	"slices"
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
}

// Plan plans the split of the record rec. chain are the objects that held what the merge moved, the survivor first and then each object it was merged into since (a chain of
// merges: the survivor of the record may have been absorbed too); the last one is the live one, or the one that is not live any more (a source retired it).
func (j SplitJob) Plan(ctx context.Context, rec MergeRecord, chain []graph.ObjectID) (graph.Batch, error) {
	rr, err := kernel.ParseID[graph.ObjectKind](rec.Absorbed)
	if err != nil {
		return graph.Batch{}, err
	}
	s, err := kernel.ParseID[graph.ObjectKind](rec.Survivor)
	if err != nil {
		return graph.Batch{}, err
	}
	if len(chain) == 0 {
		chain = []graph.ObjectID{s}
	}
	before, ok, err := j.Before.Object(ctx, rr)
	if err != nil || !ok {
		return graph.Batch{}, kernel.Errorf(graph.CodeBatchInvalid, "the absorbed object %s is not in the state before the merge", rec.Absorbed)
	}
	ot, ok := j.Reg.ObjectTypeByNo(before.TypeNo)
	if !ok {
		return graph.Batch{}, kernel.Errorf(graph.CodeBatchInvalid, "the absorbed object has an unknown type number %d", before.TypeNo)
	}
	b := graph.Batch{Kind: graph.BatchMerge, EventRef: "duplicates/split/" + rec.Absorbed,
		Objects: []graph.ObjectUpsert{{Type: ot.ID, Existing: rr, Revive: true, Name: before.Name, Attrs: before.Attrs, SourceRefs: before.SourceRefs, MinGrade: before.MinGrade}},
		Events:  []graph.IdentityEvent{{Kind: graph.EventSplit, Retired: rr, Into: s}}}
	mine := refsOf(before)
	top := chain[len(chain)-1]
	if up, changed, err := j.survivorWithout(ctx, ot, s, top, mine); err != nil {
		return b, err
	} else if changed {
		b.Objects = append(b.Objects, up)
	}
	if err := j.links(ctx, &b, rr, top, mine); err != nil {
		return b, err
	}
	live, err := j.liveOf(ctx, chain)
	if err != nil {
		return b, err
	}
	ids, err := identifierWrites(rec, rr, live)
	if err != nil {
		return b, err
	}
	b.Identifiers = ids
	return b, nil
}

// identifierWrites close the identifiers the merge moved on the objects that hold them and open them on the absorbed object again.
func identifierWrites(rec MergeRecord, rr graph.ObjectID, chain []graph.ObjectID) ([]graph.IdentifierWrite, error) {
	var out []graph.IdentifierWrite
	for _, id := range rec.Identifiers {
		scheme, err := kernel.ParseID[model.IdentifierSchemeKind](id.Scheme)
		if err != nil {
			return nil, err
		}
		for _, holder := range chain {
			out = append(out, graph.IdentifierWrite{Object: holder, Scheme: scheme, Value: id.Value, Scope: id.Scope, Close: true})
		}
		out = append(out, graph.IdentifierWrite{Object: rr, Scheme: scheme, Value: id.Value, Scope: id.Scope})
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

// refsOf are the references of the records an object was made of: the list the object has and the record each value came from.
func refsOf(r graph.ObjectRow) map[string]bool {
	out := map[string]bool{}
	for _, ref := range r.SourceRefs {
		out[ref] = true
	}
	for _, a := range r.Attrs {
		if a.SourceRef != "" {
			out[a.SourceRef] = true
		}
	}
	return out
}

// survivorWithout is the object that holds what the merge moved, without the values and the references that came from the records of the absorbed object: a value that came
// from one of them goes, and one the survivor had of its own before the merge and lost to it comes back. changed says the object is not as it is.
func (j SplitJob) survivorWithout(ctx context.Context, ot model.ObjectType, s, top graph.ObjectID, mine map[string]bool) (graph.ObjectUpsert, bool, error) {
	now, found, err := j.Now.Object(ctx, top)
	if err != nil || !found || now.SeqTo != 0 {
		return graph.ObjectUpsert{}, false, err
	}
	var own graph.ObjectRow
	hasOwn := false
	if top == s {
		if own, hasOwn, err = j.Before.Object(ctx, s); err != nil {
			return graph.ObjectUpsert{}, false, err
		}
	}
	live := map[string]bool{}
	for _, ref := range now.SourceRefs {
		live[ref] = true
	}
	attrs, changed := valuesWithout(now.Attrs, own.Attrs, hasOwn, mine, live)
	refs := make([]string, 0, len(now.SourceRefs))
	for _, ref := range now.SourceRefs {
		if mine[ref] {
			changed = true
			continue
		}
		refs = append(refs, ref)
	}
	if !changed {
		return graph.ObjectUpsert{}, false, nil
	}
	grade := now.MinGrade
	if hasOwn {
		grade = own.MinGrade
	}
	return graph.ObjectUpsert{Type: ot.ID, Existing: top, Name: now.Name, Attrs: attrs, SourceRefs: refs, MinGrade: grade}, true, nil
}

// valuesWithout are the values of an object but the ones that came from the given records; a value of its own the object had (own) is put back in the place of one that went,
// when the record it came from is still one of the object (live): a record that left it since (a split of another merge) does not come back.
func valuesWithout(now, own map[int]graph.Attr, hasOwn bool, mine, live map[string]bool) (map[int]graph.Attr, bool) {
	attrs := make(map[int]graph.Attr, len(now))
	changed := false
	for no, a := range now {
		if !mine[a.SourceRef] {
			attrs[no] = a
			continue
		}
		changed = true
		if was, ok := own[no]; hasOwn && ok && !mine[was.SourceRef] && live[was.SourceRef] {
			attrs[no] = was
		}
	}
	return attrs, changed
}

// links gives the absorbed object its links back: every link it had before the merge (the ones that went out of it and the ones that came into it), and takes the references of
// those links off the links the merge made at the survivor, retiring the ones that have no reference left. A link whose other end is not live any more is not given back (the
// next compute of its records makes it).
func (j SplitJob) links(ctx context.Context, b *graph.Batch, rr, top graph.ObjectID, mine map[string]bool) error {
	had, err := j.linksOf(ctx, rr)
	if err != nil {
		return err
	}
	merged, err := j.mergedInto(ctx)
	if err != nil {
		return err
	}
	g := &givenBack{rr: rr, top: top, merged: merged, images: &imageSet{rows: map[graph.LinkID]graph.LinkRow{}}, at: map[graph.LinkID]int{}}
	for _, l := range had {
		if err := j.giveBack(ctx, b, g, l); err != nil {
			return err
		}
	}
	for _, id := range g.images.order {
		if err := j.leave(b, id, g.images.rows[id]); err != nil {
			return err
		}
	}
	return nil
}

// givenBack is what a split has done with the links so far: the links it gives back (their place in the batch, by id) and the links of the survivor it takes the references off.
type givenBack struct {
	rr, top graph.ObjectID
	merged  map[graph.ObjectID]graph.ObjectID
	images  *imageSet
	at      map[graph.LinkID]int
}

// giveBack gives one link of the absorbed object back and takes its references off its image at the survivor.
func (j SplitJob) giveBack(ctx context.Context, b *graph.Batch, g *givenBack, l graph.LinkRow) error {
	rr, top := g.rr, g.top
	lt, ok := j.Reg.LinkTypeByNo(l.TypeNo)
	if !ok {
		return kernel.Errorf(graph.CodeBatchInvalid, "a link has an unknown type number %d", l.TypeNo)
	}
	l, live, err := j.farEndNow(ctx, l, rr, g.merged)
	if err != nil || !live {
		return err
	}
	id, err := graph.NewLinkID(lt.ID, l.Src, l.Dst, l.Discriminator)
	if err != nil {
		return err
	}
	if at, again := g.at[id]; again { // two links of the absorbed object end at one object now: one link with the references of both
		b.Links[at].SourceRefs = union(b.Links[at].SourceRefs, l.SourceRefs)
	} else {
		g.at[id] = len(b.Links)
		b.Links = append(b.Links, graph.LinkUpsert{Type: lt.ID, Src: l.Src, Dst: l.Dst, Discriminator: l.Discriminator, Grade: l.Grade, Basis: l.Basis, Attrs: l.Attrs, SourceRefs: l.SourceRefs, RefsChange: true})
	}
	if src, dst := swap(l.Src, rr, top), swap(l.Dst, rr, top); src != dst { // the link between the two has no image at the survivor
		return j.takeOff(ctx, g.images, lt.ID, src, dst, l)
	}
	return nil
}

// union is the references of two lists, each once, in order.
func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, r := range b {
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// mergedInto is where the objects that were merged since went: the object each one went into, by the history of identity now (a split puts it out again).
func (j SplitJob) mergedInto(ctx context.Context) (map[graph.ObjectID]graph.ObjectID, error) {
	events, err := j.Now.IdentityEvents(ctx)
	if err != nil {
		return nil, err
	}
	into := map[graph.ObjectID]graph.ObjectID{}
	for _, e := range events {
		switch e.Kind {
		case graph.EventMerge:
			into[e.Retired] = e.Into
		case graph.EventSplit:
			delete(into, e.Retired)
		}
	}
	return into, nil
}

// farEndNow is the link as it can be given back now: its other end is the object that is live in the place of the one it ended at (the one that was merged into another since
// is that other), and live says there is one. The link between the absorbed object and itself has no other end.
func (j SplitJob) farEndNow(ctx context.Context, l graph.LinkRow, rr graph.ObjectID, into map[graph.ObjectID]graph.ObjectID) (graph.LinkRow, bool, error) {
	end := &l.Src
	if l.Src == rr {
		end = &l.Dst
	}
	if *end == rr {
		return l, true, nil
	}
	for hops := 0; hops < MaxMergeHops*8; hops++ {
		o, found, err := j.Now.Object(ctx, *end)
		if err != nil {
			return l, false, err
		}
		if found && o.SeqTo == 0 {
			return l, true, nil
		}
		next, merged := into[*end]
		if !merged {
			return l, false, nil
		}
		*end = next
	}
	return l, false, nil
}

// imageSet are the links of the survivor the links of the absorbed object were made into, as the split leaves them.
type imageSet struct {
	rows  map[graph.LinkID]graph.LinkRow
	order []graph.LinkID
}

// takeOff takes the references of a link of the absorbed object off its image at the survivor.
func (j SplitJob) takeOff(ctx context.Context, images *imageSet, lt model.LinkTypeID, src, dst graph.ObjectID, l graph.LinkRow) error {
	id, err := graph.NewLinkID(lt, src, dst, l.Discriminator)
	if err != nil {
		return err
	}
	img, ok := images.rows[id]
	if !ok {
		cur, found, err := j.Now.Link(ctx, id)
		if err != nil || !found || cur.SeqTo != 0 {
			return err
		}
		img = cur
		images.order = append(images.order, id)
	}
	img.SourceRefs = slices.DeleteFunc(slices.Clone(img.SourceRefs), func(ref string) bool { return slices.Contains(l.SourceRefs, ref) })
	images.rows[id] = img
	return nil
}

// leave writes what is left of a link of the survivor: it is retired when no reference is left, and kept with the references that are left otherwise.
func (j SplitJob) leave(b *graph.Batch, id graph.LinkID, img graph.LinkRow) error {
	if len(img.SourceRefs) == 0 {
		b.RetireLinks = append(b.RetireLinks, id)
		return nil
	}
	lt, ok := j.Reg.LinkTypeByNo(img.TypeNo)
	if !ok {
		return kernel.Errorf(graph.CodeBatchInvalid, "a link has an unknown type number %d", img.TypeNo)
	}
	b.Links = append(b.Links, graph.LinkUpsert{Type: lt.ID, Src: img.Src, Dst: img.Dst, Discriminator: img.Discriminator, Grade: img.Grade, Basis: img.Basis, Attrs: img.Attrs, SourceRefs: img.SourceRefs, RefsChange: true})
	return nil
}

// linksOf are the links the object had before the merge, each once.
func (j SplitJob) linksOf(ctx context.Context, rr graph.ObjectID) ([]graph.LinkRow, error) {
	var had []graph.LinkRow
	seen := map[graph.LinkID]bool{}
	for _, dir := range []graph.Direction{graph.Out, graph.In} {
		rows, err := j.Before.LinksOf(ctx, rr, dir)
		if err != nil {
			return nil, err
		}
		for _, l := range rows {
			if !seen[l.ID] {
				seen[l.ID] = true
				had = append(had, l)
			}
		}
	}
	return had, nil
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
	return j.keysOfSides(ctx, now, mine, theirs, hash, out)
}

// keysOfSides adds to the origin the keys the values of each side make and the names of all the keys of the object.
func (j SplitJob) keysOfSides(ctx context.Context, now graph.ObjectRow, mine, theirs map[string]bool, hash KeyHasher, out SplitOrigin) (SplitOrigin, error) {
	var err error
	for _, side := range []struct {
		to   *map[string]string
		refs map[string]bool
	}{{&out.Absorbed.Keys, mine}, {&out.Survivor.Keys, theirs}, {&out.Names, nil}} {
		if *side.to, err = j.keysOf(ctx, now, side.refs, hash); err != nil {
			return out, err
		}
	}
	return out, nil
}

// keysOf are the keys (by signature, with the name of each) the values of an object that came from the given records make; with no records, the keys of all its values.
func (j SplitJob) keysOf(ctx context.Context, now graph.ObjectRow, refs map[string]bool, hash KeyHasher) (map[string]string, error) {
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
	f, err := NewFacts(j.Reg, j.Now).Of(ctx, judge, row)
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
