package duplicates

import (
	"context"
	"slices"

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
	ids, err := identifierWrites(rec, rr, chain)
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
	images := &imageSet{rows: map[graph.LinkID]graph.LinkRow{}}
	for _, l := range had {
		lt, ok := j.Reg.LinkTypeByNo(l.TypeNo)
		if !ok {
			return kernel.Errorf(graph.CodeBatchInvalid, "a link has an unknown type number %d", l.TypeNo)
		}
		if live, err := j.otherEndLive(ctx, l, rr); err != nil || !live {
			if err != nil {
				return err
			}
			continue
		}
		b.Links = append(b.Links, graph.LinkUpsert{Type: lt.ID, Src: l.Src, Dst: l.Dst, Discriminator: l.Discriminator, Grade: l.Grade, Basis: l.Basis, Attrs: l.Attrs, SourceRefs: l.SourceRefs, RefsChange: true})
		if src, dst := swap(l.Src, rr, top), swap(l.Dst, rr, top); src != dst { // the link between the two has no image at the survivor
			if err := j.takeOff(ctx, images, lt.ID, src, dst, l); err != nil {
				return err
			}
		}
	}
	for _, id := range images.order {
		if err := j.leave(b, id, images.rows[id]); err != nil {
			return err
		}
	}
	return nil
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

// otherEndLive says that the object at the other end of a link of the absorbed object is live now (the link to the absorbed object itself, a loop, has none).
func (j SplitJob) otherEndLive(ctx context.Context, l graph.LinkRow, rr graph.ObjectID) (bool, error) {
	other := l.Src
	if other == rr {
		other = l.Dst
	}
	if other == rr {
		return true, nil
	}
	o, found, err := j.Now.Object(ctx, other)
	return found && o.SeqTo == 0, err
}
