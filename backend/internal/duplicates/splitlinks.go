package duplicates

import (
	"context"
	"slices"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// links gives the absorbed object its links back and takes the references of those links off the links the merge made at the survivor, retiring the ones that have no reference
// left (the moves say which records stand under which links after that). A link the object had before the merge is given back when the survivor still has its image with a
// record of it standing under it: a record that was read again while merged and made another link, or made none, does not get the link back that it made before. The links
// the records of the object made while merged (they stand at the survivor, with references of those records) go to the object as well. A link whose other end is not live any more
// is not given back (the next compute of its records makes it).
func (j SplitJob) links(ctx context.Context, b *graph.Batch, rr, top graph.ObjectID, mine map[string]bool) ([]LinkMove, error) {
	had, err := j.linksOf(ctx, rr)
	if err != nil {
		return nil, err
	}
	merged, err := j.mergedInto(ctx)
	if err != nil {
		return nil, err
	}
	g := &givenBack{rr: rr, top: top, merged: merged, images: &imageSet{rows: map[graph.LinkID]graph.LinkRow{}}, at: map[graph.LinkID]int{}}
	for _, l := range had {
		if err := j.giveBack(ctx, b, g, l); err != nil {
			return nil, err
		}
	}
	if err := j.giveMade(ctx, b, g, mine); err != nil {
		return nil, err
	}
	for _, id := range g.images.order {
		if err := j.leave(b, id, g.images.rows[id]); err != nil {
			return nil, err
		}
	}
	return g.moves, nil
}

// givenBack is what a split has done with the links so far: the links it gives back (their place in the batch, by id), the links of the survivor it takes the references off and
// the records that stand under other links now.
type givenBack struct {
	rr, top graph.ObjectID
	merged  map[graph.ObjectID]graph.ObjectID
	images  *imageSet
	at      map[graph.LinkID]int
	moves   []LinkMove
}

// give puts a link in the batch for the absorbed object, with the references of the records of it (once: two links that end at one object now are one link with the references of
// both), and says that those records stand under it now in the place of the link they stood under (from).
func (g *givenBack) give(b *graph.Batch, up graph.LinkUpsert, from graph.LinkID) error {
	id, err := graph.NewLinkID(up.Type, up.Src, up.Dst, up.Discriminator)
	if err != nil {
		return err
	}
	if at, again := g.at[id]; again {
		b.Links[at].SourceRefs = union(b.Links[at].SourceRefs, up.SourceRefs)
	} else {
		g.at[id] = len(b.Links)
		b.Links = append(b.Links, up)
	}
	g.moves = append(g.moves, LinkMove{Old: from, New: id, Refs: up.SourceRefs})
	return nil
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
	from, refs := l.ID, l.SourceRefs
	src, dst := swap(l.Src, rr, top), swap(l.Dst, rr, top)
	if src != dst { // the link between the two has no image at the survivor
		image, err := graph.NewLinkID(lt.ID, src, dst, l.Discriminator)
		if err != nil {
			return err
		}
		img, found, err := j.imageOf(ctx, g.images, image)
		if err != nil {
			return err
		}
		if refs = refsIn(l.SourceRefs, img.SourceRefs); !found || len(refs) == 0 {
			return nil // no record of the link stands under it any more: the sources dropped it while the objects were merged
		}
		from = image
	}
	if err := g.give(b, graph.LinkUpsert{Type: lt.ID, Src: l.Src, Dst: l.Dst, Discriminator: l.Discriminator, Grade: l.Grade, Basis: l.Basis, Attrs: l.Attrs, SourceRefs: refs, RefsChange: true}, from); err != nil {
		return err
	}
	if src != dst {
		return j.takeOff(ctx, g.images, from, l)
	}
	return nil
}

// giveMade gives the absorbed object the links its records made while the objects were merged: the links of the survivor with references of those records (mine) that were not
// given back as links it had before. They end at the survivor; the split ends them at the absorbed object, and takes the references off them.
func (j SplitJob) giveMade(ctx context.Context, b *graph.Batch, g *givenBack, mine map[string]bool) error {
	seen := map[graph.LinkID]bool{}
	for _, dir := range []graph.Direction{graph.Out, graph.In} {
		rows, err := j.Now.LinksOf(ctx, g.top, dir)
		if err != nil {
			return err
		}
		for _, l := range rows {
			if l.SeqTo != 0 || seen[l.ID] || l.Src == l.Dst {
				continue
			}
			seen[l.ID] = true
			if err := j.giveMadeLink(ctx, b, g, l, mine); err != nil {
				return err
			}
		}
	}
	return nil
}

func (j SplitJob) giveMadeLink(ctx context.Context, b *graph.Batch, g *givenBack, l graph.LinkRow, mine map[string]bool) error {
	if _, done := g.images.rows[l.ID]; done {
		return nil
	}
	var refs []string
	for _, ref := range l.SourceRefs {
		if mine[ref] {
			refs = append(refs, ref)
		}
	}
	lt, ok := j.Reg.LinkTypeByNo(l.TypeNo)
	if !ok || len(refs) == 0 {
		return nil
	}
	src, dst := swap(l.Src, g.top, g.rr), swap(l.Dst, g.top, g.rr)
	if err := g.give(b, graph.LinkUpsert{Type: lt.ID, Src: src, Dst: dst, Discriminator: l.Discriminator, Grade: l.Grade, Basis: l.Basis, Attrs: l.Attrs, SourceRefs: refs, RefsChange: true}, l.ID); err != nil {
		return err
	}
	return j.takeOff(ctx, g.images, l.ID, graph.LinkRow{SourceRefs: refs})
}

// refsIn are the references of the first list that the second has, in order.
func refsIn(list, in []string) []string {
	var out []string
	for _, r := range list {
		if slices.Contains(in, r) {
			out = append(out, r)
		}
	}
	return out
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

// imageOf is the link of the survivor a link of the absorbed object was made into, as the split leaves it so far; found is false when the survivor has none.
func (j SplitJob) imageOf(ctx context.Context, images *imageSet, id graph.LinkID) (graph.LinkRow, bool, error) {
	if img, ok := images.rows[id]; ok {
		return img, true, nil
	}
	cur, found, err := j.Now.Link(ctx, id)
	if err != nil || !found || cur.SeqTo != 0 {
		return graph.LinkRow{}, false, err
	}
	return cur, true, nil
}

// takeOff takes the references of a link of the absorbed object off its image at the survivor.
func (j SplitJob) takeOff(ctx context.Context, images *imageSet, image graph.LinkID, l graph.LinkRow) error {
	img, ok, err := j.imageOf(ctx, images, image)
	if err != nil || !ok {
		return err
	}
	if _, listed := images.rows[image]; !listed {
		images.order = append(images.order, image)
	}
	img.SourceRefs = slices.DeleteFunc(slices.Clone(img.SourceRefs), func(ref string) bool { return slices.Contains(l.SourceRefs, ref) })
	images.rows[image] = img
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
