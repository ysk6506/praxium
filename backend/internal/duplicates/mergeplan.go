package duplicates

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The merge of two objects that a person decided are one thing (ADR-0242 decision 4), as the batch that the writer of the KG applies. The planner reads the two objects
// and their links in one snapshot and writes nothing; what it gives is the whole of steps 1 to 6 of the decision, so the apply of it is one change of the KG, in as many
// chunks as the writer cuts it in, the identity event in the last.

// DefaultMaxLinks is how many links the absorbed object may have for a merge (merge_max_links, an assumption of defaults.md): a pair with more is refused as too large.
const DefaultMaxLinks = 50000

// Place is where the source of a value stands in the order of the sources (ADR-0148): the rank of the attribute in the feed, the rank of the source and its id. The lower
// is first.
type Place struct {
	AttrRank, SourceRank int
	SourceID             string
}

// Placer gives the place of a value by the type and the attribute and the reference of the record it came from. A nil Placer puts every value at one place.
type Placer func(typeNo, attrNo int, ref string) Place

// Differing is a property of the two objects with a value on each side that is not the same: where it is and the grades of the value that stayed and of the one that lost,
// never a value (the problem list may be read by one who may not read the value).
type Differing struct {
	AttrNo               int
	Property             string
	KeptGrade, LostGrade model.Grade
	Survivor             bool
}

// MergeJob plans merges over a snapshot of the KG.
type MergeJob struct {
	Reg      *model.Registry
	Snap     graph.Snapshot
	Placer   Placer
	MaxLinks int
	// Values makes the values of the merged object from the records that stand under the objects of Under, by the rule a run makes them by (ADR-0264): the value of an
	// attribute both objects have is the one it gives. Without it (or when it makes none) the order of the values (graph.OrderValues) is asked of what the two objects
	// say of their values, which knows the places of the sources and not the order the records were opened in.
	Values ValueComputer
	KG     graph.KGID
	Under  []string
}

// MergePlan is what the merge of one pair is.
type MergePlan struct {
	Survivor, Absorbed graph.ObjectID
	TypeID             model.ObjectTypeID
	Batch              graph.Batch
	// Links is how many links of the absorbed object move (the ones that were the survivor's own count none).
	Links       int
	Differing   []Differing
	Identifiers []graph.IdentifierRecord
	// ScopeChanges are the scope keys (by property name) whose value the two objects have and differ in.
	ScopeChanges []string
	// TooLarge says the absorbed object has more links than MaxLinks: nothing is planned.
	TooLarge bool
	// Done says there is nothing to do: the absorbed object is not live (it was merged already).
	Done bool
}

// Plan plans the merge of the absorbed object into the survivor.
func (j MergeJob) Plan(ctx context.Context, survivor, absorbed graph.ObjectID) (MergePlan, error) {
	plan := MergePlan{Survivor: survivor, Absorbed: absorbed}
	s, r, ok, err := j.rows(ctx, survivor, absorbed)
	if err != nil || !ok {
		plan.Done = err == nil
		return plan, err
	}
	ot, ok := j.Reg.ObjectTypeByNo(s.TypeNo)
	if !ok || s.TypeNo != r.TypeNo {
		return plan, kernel.Errorf(graph.CodeBatchInvalid, "the two objects of a merge are of one known type")
	}
	plan.TypeID = ot.ID
	moved, tooLarge, err := j.links(ctx, &plan, r)
	if err != nil || tooLarge {
		plan.TooLarge = tooLarge
		return plan, err
	}
	computed, err := j.computed(ctx, survivor)
	if err != nil {
		return plan, err
	}
	up := j.mergedObject(&plan, ot, s, r, computed)
	plan.Batch.Objects = append(plan.Batch.Objects, up)
	plan.Batch.RetireObjects = []graph.ObjectID{absorbed}
	if err := j.identifiers(ctx, &plan); err != nil {
		return plan, err
	}
	if err := j.volatiles(ctx, &plan, ot, s, r); err != nil {
		return plan, err
	}
	plan.Batch.Kind = graph.BatchMerge
	plan.Batch.EventRef = "duplicates/" + absorbed.String()
	plan.Batch.Events = []graph.IdentityEvent{{Kind: graph.EventMerge, Retired: absorbed, Into: survivor, LinkMap: moved}}
	return plan, nil
}

// rows reads the two objects; ok is false when the absorbed one is not live (a merge that was done), and an error when the survivor is not.
func (j MergeJob) rows(ctx context.Context, survivor, absorbed graph.ObjectID) (s, r graph.ObjectRow, ok bool, err error) {
	r, found, err := j.Snap.Object(ctx, absorbed)
	if err != nil || !found || r.SeqTo != 0 {
		return s, r, false, err
	}
	s, found, err = j.Snap.Object(ctx, survivor)
	if err != nil {
		return s, r, false, err
	}
	if !found || s.SeqTo != 0 {
		return s, r, false, kernel.Errorf(graph.CodeBatchInvalid, "the survivor %s of a merge is not a live object", survivor)
	}
	return s, r, true, nil
}

// maxLinks is the limit: DefaultMaxLinks for none given, and none at all for a negative one (a test of the limit uses it).
func (j MergeJob) maxLinks() int {
	switch {
	case j.MaxLinks > 0:
		return j.MaxLinks
	case j.MaxLinks < 0:
		return 0
	}
	return DefaultMaxLinks
}

// links moves the links of the absorbed object to the survivor (step 3): a link of the same type, discriminator and ends that the survivor has takes the references of the
// moved one, the link between the two is dropped, and every moved link is told in the map of the identity event.
func (j MergeJob) links(ctx context.Context, plan *MergePlan, r graph.ObjectRow) ([]graph.LinkMapping, bool, error) {
	var mine []graph.LinkRow
	for _, dir := range []graph.Direction{graph.Out, graph.In} {
		rows, err := j.Snap.LinksOf(ctx, r.ID, dir)
		if err != nil {
			return nil, false, err
		}
		mine = append(mine, rows...)
		if len(mine) > j.maxLinks() {
			return nil, true, nil
		}
	}
	var mapping []graph.LinkMapping
	made, retired := map[graph.LinkID]int{}, map[graph.LinkID]bool{}
	for _, l := range mine {
		if retired[l.ID] {
			continue // a link of the absorbed object to itself is listed in both directions
		}
		retired[l.ID] = true
		plan.Batch.RetireLinks = append(plan.Batch.RetireLinks, l.ID)
		src, dst := swap(l.Src, r.ID, plan.Survivor), swap(l.Dst, r.ID, plan.Survivor)
		if src == dst {
			continue // the link between the two, or a link of the absorbed object to itself, is no link of the survivor
		}
		lt, ok := j.Reg.LinkTypeByNo(l.TypeNo)
		if !ok {
			return nil, false, kernel.Errorf(graph.CodeBatchInvalid, "a link has an unknown type number %d", l.TypeNo)
		}
		id, err := graph.NewLinkID(lt.ID, src, dst, l.Discriminator)
		if err != nil {
			return nil, false, err
		}
		mapping = append(mapping, graph.LinkMapping{Old: l.ID, New: id})
		if at, dup := made[id]; dup {
			plan.Batch.Links[at].SourceRefs = unionRefs(plan.Batch.Links[at].SourceRefs, l.SourceRefs)
			continue
		}
		up, err := j.movedLink(ctx, lt.ID, id, l, src, dst)
		if err != nil {
			return nil, false, err
		}
		made[id] = len(plan.Batch.Links)
		plan.Batch.Links = append(plan.Batch.Links, up)
		plan.Links++
	}
	return mapping, false, nil
}

// movedLink is the link the survivor has in place of a link of the absorbed object: the survivor's own where it has one (it keeps its values and takes the references), the
// moved one where it has none.
func (j MergeJob) movedLink(ctx context.Context, lt model.LinkTypeID, id graph.LinkID, l graph.LinkRow, src, dst graph.ObjectID) (graph.LinkUpsert, error) {
	own, has, err := j.Snap.Link(ctx, id)
	if err != nil {
		return graph.LinkUpsert{}, err
	}
	up := graph.LinkUpsert{Type: lt, Src: src, Dst: dst, Discriminator: l.Discriminator, Grade: l.Grade, Basis: l.Basis, Attrs: l.Attrs, SourceRefs: l.SourceRefs, RefsChange: true}
	if has && own.SeqTo == 0 {
		up.Grade, up.Basis, up.Attrs = own.Grade, own.Basis, own.Attrs
		up.SourceRefs = unionRefs(own.SourceRefs, l.SourceRefs)
	}
	return up, nil
}

func swap(id, from, to graph.ObjectID) graph.ObjectID {
	if id == from {
		return to
	}
	return id
}

func unionRefs(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range [][]string{a, b} {
		for _, x := range list {
			if !seen[x] {
				seen[x] = true
				out = append(out, x)
			}
		}
	}
	sort.Strings(out)
	return out
}

// mergedObject is the survivor with the values of both (step 4 and 5): a value only one of them has stays, and of two that are not the same the one of the first source in the
// order of the sources, then the later one, then the survivor's. What lost is told by place and grade in plan.Differing.
func (j MergeJob) mergedObject(plan *MergePlan, ot model.ObjectType, s, r graph.ObjectRow, computed map[int]graph.Attr) graph.ObjectUpsert {
	attrs := map[int]graph.Attr{}
	nos := map[int]bool{}
	for no := range s.Attrs {
		nos[no] = true
	}
	for no := range r.Attrs {
		nos[no] = true
	}
	scope := j.scopeSlots(ot.ID)
	for no := range nos {
		sa, hasS := s.Attrs[no]
		ra, hasR := r.Attrs[no]
		switch {
		case !hasR:
			attrs[no] = sa
		case !hasS:
			attrs[no] = ra
		default:
			win, lose, survivor := j.choose(ot.TypeNo, no, sa, ra, computed)
			attrs[no] = win
			if !sameValue(sa.Value, ra.Value) {
				plan.Differing = append(plan.Differing, Differing{AttrNo: no, Property: j.propertyName(ot.ID, no), KeptGrade: win.Grade, LostGrade: lose.Grade, Survivor: survivor})
				if name, ok := scope[no]; ok {
					plan.ScopeChanges = append(plan.ScopeChanges, name)
				}
			}
		}
	}
	sort.Slice(plan.Differing, func(a, b int) bool { return plan.Differing[a].AttrNo < plan.Differing[b].AttrNo })
	sort.Strings(plan.ScopeChanges)
	return graph.ObjectUpsert{Type: ot.ID, Existing: s.ID, Name: j.shownName(ot.ID, attrs, s.Name), Attrs: attrs, SourceRefs: unionRefs(s.SourceRefs, r.SourceRefs), MinGrade: higherGrade(s.MinGrade, r.MinGrade)}
}

// shownName is the name the merged object shows: the value of its name that stayed (as a reading of the sources again names an object by the value of its name that wins,
// ADR-0264), and the survivor's own name when the value is no text or there is none. The survivor's own name would show one name until the next run and another after it whenever
// the winning value is the absorbed object's.
func (j MergeJob) shownName(id model.ObjectTypeID, attrs map[int]graph.Attr, own string) string {
	for _, p := range j.Reg.EffectiveProperties(id) {
		if p.Name != "name" {
			continue
		}
		if v, ok := attrs[p.AttrNo].Value.(string); ok && v != "" {
			return v
		}
	}
	return own
}

// computed is the value each attribute has by the rule of a run, made from the records that stand under the objects of the merge: nothing when the job has no computer or the
// computer makes none (no record stands under the objects, or one cannot be read).
func (j MergeJob) computed(ctx context.Context, survivor graph.ObjectID) (map[int]graph.Attr, error) {
	if j.Values == nil || len(j.Under) == 0 {
		return nil, nil
	}
	got, err := j.Values(ctx, j.KG, j.Under, []ValueGroup{{Object: survivor, Take: func(string) bool { return true }}})
	if err != nil || len(got) == 0 || !got[0].Made {
		return nil, err
	}
	return got[0].Attrs, nil
}

// choose chooses between the survivor's value and the absorbed one's: the value the records give by the rule of a run when it is known (computed), else the order of the values
// asked of what the two objects say of them. The one the records give is the object's own record of a value that stays, so a run that reads the sources again after the merge
// finds the value it would have chosen and changes none.
func (j MergeJob) choose(typeNo, no int, s, r graph.Attr, computed map[int]graph.Attr) (win, lose graph.Attr, survivor bool) {
	if c, ok := computed[no]; ok {
		if c.SourceRef == r.SourceRef && c.SourceRef != s.SourceRef {
			return c, s, false
		}
		return c, r, c.SourceRef == s.SourceRef || c.SourceRef != r.SourceRef
	}
	return j.pick(typeNo, no, s, r)
}

// pick chooses between the survivor's value and the absorbed one's by the order of the values (graph.OrderValues, the one a run chooses by): the attribute's rank, the order of
// the sources, then the reference of the record, since what the objects say of a value does not say when its record was opened. Two values of one place and one record are the
// survivor's.
func (j MergeJob) pick(typeNo, no int, s, r graph.Attr) (win, lose graph.Attr, survivor bool) {
	ps, pr := j.place(typeNo, no, s.SourceRef), j.place(typeNo, no, r.SourceRef)
	seatS := graph.ValueSeat{AttrRank: ps.AttrRank, Key: s.SourceRef}
	seatR := graph.ValueSeat{AttrRank: pr.AttrRank, Key: r.SourceRef}
	switch {
	case ps.SourceRank != pr.SourceRank:
		seatS.Place, seatR.Place = placeOf(ps.SourceRank < pr.SourceRank)
	case ps.SourceID != pr.SourceID:
		seatS.Place, seatR.Place = placeOf(ps.SourceID < pr.SourceID)
	}
	step, before := graph.OrderValues(seatS, seatR)
	survivor = step == graph.StepSame || before
	if survivor {
		return s, r, true
	}
	return r, s, false
}

// placeOf is the places of two sources, the first at 0 when it comes first.
func placeOf(firstFirst bool) (first, second int) {
	if firstFirst {
		return 0, 1
	}
	return 1, 0
}

func (j MergeJob) place(typeNo, no int, ref string) Place {
	if j.Placer == nil {
		return Place{SourceID: SourceOf(ref)}
	}
	return j.Placer(typeNo, no, ref)
}

// higherGrade is the better of two grades (fact, then assumed, then unknown): the object keeps the minimum grade of the one that was surer.
func higherGrade(a, b model.Grade) model.Grade {
	order := model.Grades()
	for _, g := range order {
		if g == a || g == b {
			return g
		}
	}
	return a
}

func sameValue(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

func (j MergeJob) propertyName(id model.ObjectTypeID, no int) string {
	for _, p := range j.Reg.EffectiveProperties(id) {
		if p.AttrNo == no {
			return p.Name
		}
	}
	return fmt.Sprintf("attr_%d", no)
}

// scopeSlots are the scope keys of the type by attribute number.
func (j MergeJob) scopeSlots(id model.ObjectTypeID) map[int]string {
	out := map[int]string{}
	for _, pid := range j.Reg.ScopeKeys(id) {
		if ref, ok := j.Reg.Property(pid); ok {
			out[ref.Property.AttrNo] = ref.Property.Name
		}
	}
	return out
}

// identifiers moves the identifiers the absorbed object holds to the survivor (step 2): the interval of the absorbed object is closed and one is opened for the survivor,
// unless it holds the same already. The survivor keeps its own, even of the same scheme with another value.
func (j MergeJob) identifiers(ctx context.Context, plan *MergePlan) error {
	lister, ok := j.Snap.(graph.IdentifierLister)
	if !ok {
		return nil
	}
	recs, err := lister.IdentifiersOf(ctx, plan.Absorbed)
	if err != nil {
		return err
	}
	for _, rec := range recs {
		scheme, err := kernel.ParseID[model.IdentifierSchemeKind](rec.Scheme)
		if err != nil {
			return err
		}
		plan.Batch.Identifiers = append(plan.Batch.Identifiers,
			graph.IdentifierWrite{Object: plan.Absorbed, Scheme: scheme, Value: rec.Value, Scope: rec.Scope, Close: true},
			graph.IdentifierWrite{Object: plan.Survivor, Scheme: scheme, Value: rec.Value, Scope: rec.Scope})
		plan.Identifiers = append(plan.Identifiers, rec)
	}
	return nil
}

// volatiles moves the volatile values the survivor lacks, or the absorbed object's where its source comes first.
func (j MergeJob) volatiles(ctx context.Context, plan *MergePlan, ot model.ObjectType, s, r graph.ObjectRow) error {
	for _, p := range j.Reg.EffectiveProperties(ot.ID) {
		if p.EffectiveHistory() != model.HistoryVolatile {
			continue
		}
		rv, hasR, err := j.Snap.Volatile(ctx, r.ID, p.AttrNo)
		if err != nil || !hasR {
			return err
		}
		sv, hasS, err := j.Snap.Volatile(ctx, s.ID, p.AttrNo)
		if err != nil {
			return err
		}
		if hasS {
			sa := graph.Attr{Value: sv.Value, SourceTime: sv.SeenAt, SourceRef: sv.Ref}
			ra := graph.Attr{Value: rv.Value, SourceTime: rv.SeenAt, SourceRef: rv.Ref}
			if _, _, survivor := j.pick(ot.TypeNo, p.AttrNo, sa, ra); survivor {
				continue
			}
		}
		plan.Batch.Volatile = append(plan.Batch.Volatile, graph.VolatileWrite{Object: s.ID, AttrNo: p.AttrNo, Value: rv.Value, Grade: rv.Grade, Basis: rv.Basis, SeenAt: rv.SeenAt, Ref: rv.Ref})
	}
	return nil
}
