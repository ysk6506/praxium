package query

import (
	"context"
	"reflect"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The difference of two KG versions (ADR-0009 decision 3, kg-storage.md 6, REQ-130): what an object, an attribute or a link was
// and is, read from the two sealed versions side by side. Both are read in id order and walked together, so the answer needs no
// more memory than a page of each and is the same however the versions came about. A volatile attribute has no history and is
// not in a version, so it is not in the difference.

// Kinds of change in a difference (the words of the change list, kg-queries.md 3).
const (
	DiffAdded   = "added"
	DiffChanged = "changed"
	DiffRetired = "retired"
)

// Entities of a difference.
const (
	DiffObject = "object"
	DiffLink   = "link"
)

// DiffInput is the input of the difference: the KG, the version it is read from and the one it is read to (both ids of sealed
// versions of the KG), and what narrows it. Common.Limit and Common.Cursor page the items; Common.Shape summary gives the counts
// only. kg_version_id and change_seq of Common are not used here: the two versions are the read points.
type DiffInput struct {
	Common
	From, To string
	// Entity is object or link; empty is both.
	Entity string
	// Type is an object type name or a link type name; empty is every type.
	Type string
	// Changes is any of added, changed and retired; empty is all three.
	Changes []string
}

// DiffVersion names one side of a difference.
type DiffVersion struct {
	KGVersionID string `json:"kg_version_id"`
	ChangeSeq   int64  `json:"change_seq"`
}

// DiffCount counts the changes of one entity kind.
type DiffCount struct {
	Added   int `json:"added"`
	Changed int `json:"changed"`
	Retired int `json:"retired"`
}

// DiffCounts counts what the caller may see, apart from the page: hidden objects and the links at them are not counted.
type DiffCounts struct {
	Objects DiffCount `json:"objects"`
	Links   DiffCount `json:"links"`
}

// DiffField is one field of an object or a link that is not an attribute: display_name, grade and basis.
type DiffField struct {
	Name   string `json:"name"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// DiffAttribute is one attribute of a changed entity: added (it has a value now), removed (it has none now) or changed. A value
// the caller may not read is masked: the attribute and its change are there, the values are not (access-control.md 7-3).
type DiffAttribute struct {
	Name         string `json:"name"`
	Change       string `json:"change"`
	Before       any    `json:"before"`
	After        any    `json:"after"`
	Masked       bool   `json:"masked,omitempty"`
	BeforeGrade  string `json:"before_grade,omitempty"`
	AfterGrade   string `json:"after_grade,omitempty"`
	BeforeBasis  string `json:"before_basis,omitempty"`
	AfterBasis   string `json:"after_basis,omitempty"`
	GradeChanged bool   `json:"grade_changed,omitempty"`
}

// DiffItem is one object or link that differs. A changed one lists what changed in it; an added or retired one is named only.
type DiffItem struct {
	Entity      string          `json:"entity"`
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	Change      string          `json:"change"`
	DisplayName string          `json:"display_name,omitempty"`
	SrcID       string          `json:"src_id,omitempty"`
	DstID       string          `json:"dst_id,omitempty"`
	Fields      []DiffField     `json:"fields,omitempty"`
	Attributes  []DiffAttribute `json:"attributes,omitempty"`
}

// DiffData is the body of the answer of the difference.
type DiffData struct {
	From   DiffVersion `json:"from"`
	To     DiffVersion `json:"to"`
	Counts DiffCounts  `json:"counts"`
	Items  []DiffItem  `json:"items,omitempty"`
}

// CodeVersionNotFound is a KG version that does not exist in the KG (not_found.resource).
const CodeVersionNotFound kernel.Code = "query_version_not_found"

// versionMissing says which version was not found.
type versionMissing struct {
	id  string
	err *kernel.Error
}

func (e *versionMissing) Error() string { return e.err.Error() }
func (e *versionMissing) Unwrap() error { return e.err }

// MissingVersionOf is the id of the version an error says is not there, or "".
func MissingVersionOf(err error) string {
	for err != nil {
		if m, ok := err.(*versionMissing); ok {
			return m.id
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return ""
		}
		err = u.Unwrap()
	}
	return ""
}

// Diff answers the difference of two versions of a KG, from the first to the second, as far as the caller may read.
func (e *Engine) Diff(ctx context.Context, in DiffInput, f ReadFilter) (Answer[DiffData], error) {
	var zero Answer[DiffData]
	c, err := e.normalize(in.Common)
	if err != nil {
		return zero, err
	}
	in.Common = c
	if err := e.checkDiffInput(in); err != nil {
		return zero, err
	}
	kg, err := e.src.GetKG(ctx, c.KG)
	if err != nil {
		return zero, err
	}
	vs, err := e.src.Versions(ctx, kg.ID)
	if err != nil {
		return zero, err
	}
	from, err := findVersion(vs, in.From)
	if err != nil {
		return zero, err
	}
	to, err := findVersion(vs, in.To)
	if err != nil {
		return zero, err
	}
	fp := fingerprint("diff", in.From, in.To, in.Entity, in.Type, in.Changes, in.Shape)
	d := &differ{e: e, in: in, fp: fp, want: wantSet(in.Changes), gen: kg.Generation}
	if c.Cursor != "" {
		cur, err := decodeCursor(c.Cursor, fp)
		if err != nil {
			return zero, err
		}
		if cur.Gen != kg.Generation {
			return zero, kernel.Errorf(graph.CodeGenerationChanged, "the cursor is of generation %d, the KG is at %d", cur.Gen, kg.Generation)
		}
		d.after = cur.After
	}
	if d.rFrom, err = e.openVersion(ctx, kg, c, from, f); err != nil {
		return zero, err
	}
	if d.rTo, err = e.openVersion(ctx, kg, c, to, f); err != nil {
		return zero, err
	}
	data := DiffData{From: DiffVersion{from.ID.String(), from.SealedSeq}, To: DiffVersion{to.ID.String(), to.SealedSeq}}
	if err := d.run(ctx); err != nil {
		return zero, err
	}
	data.Counts, data.Items = d.counts, d.items
	if in.Shape == ShapeItems && data.Items == nil {
		data.Items = []DiffItem{}
	}
	rc := ResultComplete{Total: d.total, Returned: len(d.items)}
	if d.more {
		reason := "limit"
		rc.Truncated, rc.Reason = true, &reason
		next := cursor{Gen: kg.Generation, Seq: to.SealedSeq, Version: to.ID.String(), Query: fp, After: d.items[len(d.items)-1].key()}.encode()
		rc.NextCursor = &next
	}
	env, err := e.envelope(ctx, d.rTo, rc)
	if err != nil {
		return zero, err
	}
	return Answer[DiffData]{Meta: env, Data: data}, nil
}

func (e *Engine) checkDiffInput(in DiffInput) error {
	switch {
	case in.From == "":
		return inputf("from", "give the version to read the difference from")
	case in.To == "":
		return inputf("to", "give the version to read the difference to")
	case in.KGVersionID != "" || in.ChangeSeq != nil:
		return inputf("kg_version_id", "a difference is read between the two versions of its path, not at kg_version_id or change_seq")
	}
	switch in.Entity {
	case "", DiffObject, DiffLink:
	default:
		return inputf("entity", "entity %q is not object or link", in.Entity)
	}
	if in.Type != "" {
		_, isObject := e.types.byName[in.Type]
		isLink := false
		for _, lt := range e.links {
			isLink = isLink || lt.Name == in.Type
		}
		if !isObject && !isLink {
			return inputf("type", "no object type or link type %q", in.Type)
		}
	}
	for _, ch := range in.Changes {
		if ch != DiffAdded && ch != DiffChanged && ch != DiffRetired {
			return inputf("change", "change %q is not added, changed or retired", ch)
		}
	}
	return nil
}

func wantSet(changes []string) map[string]bool {
	out := map[string]bool{DiffAdded: true, DiffChanged: true, DiffRetired: true}
	if len(changes) == 0 {
		return out
	}
	out = map[string]bool{}
	for _, ch := range changes {
		out[ch] = true
	}
	return out
}

func findVersion(vs []graph.Version, id string) (graph.Version, error) {
	for _, v := range vs {
		if v.ID.String() == id {
			return v, nil
		}
	}
	return graph.Version{}, &versionMissing{id: id, err: kernel.Errorf(CodeVersionNotFound, "no version %q in the KG", id)}
}

// openVersion opens the snapshot of one sealed version.
func (e *Engine) openVersion(ctx context.Context, kg graph.KG, c Common, v graph.Version, f ReadFilter) (*read, error) {
	snap, err := e.src.Snapshot(ctx, graph.ReadPoint{KG: kg.ID, Generation: kg.Generation, Kind: graph.ReadVersion, Version: v.ID})
	if err != nil {
		return nil, err
	}
	return &read{kg: kg, c: c, filter: f, use: newUsage(e.clock.Now()), hid: newHidden(), cache: map[graph.ObjectID]visible{}, snap: snap, info: snap.Info()}, nil
}

// key is the place of an item in the order of the answer: the objects by id, then the links by id.
func (it DiffItem) key() string { return diffKey(it.Entity, it.ID) }

func diffKey(entity, id string) string {
	if entity == DiffObject {
		return "1:" + id
	}
	return "2:" + id
}

// differ is one pass over the two versions.
type differ struct {
	e          *Engine
	in         DiffInput
	fp         string
	want       map[string]bool
	gen        int
	after      string
	rFrom, rTo *read
	counts     DiffCounts
	items      []DiffItem
	total      int
	more       bool
}

func (d *differ) run(ctx context.Context) error {
	if d.in.Entity != DiffLink {
		if err := d.objects(ctx); err != nil {
			return err
		}
	}
	if d.in.Entity != DiffObject {
		return d.links(ctx)
	}
	return nil
}

// walker reads one side of a walk in id order, a page at a time.
type pairWalker[R any] struct {
	fetch func(ctx context.Context, last *R) ([]R, error)
	buf   []R
	pos   int
	last  *R
	end   bool
}

func (w *pairWalker[R]) peek(ctx context.Context) (*R, error) {
	if w.pos >= len(w.buf) {
		if w.end {
			return nil, nil
		}
		page, err := w.fetch(ctx, w.last)
		if err != nil {
			return nil, err
		}
		w.end = len(page) < scanPage
		w.buf, w.pos = page, 0
		if len(page) == 0 {
			return nil, nil
		}
	}
	return &w.buf[w.pos], nil
}

func (w *pairWalker[R]) pop() {
	row := w.buf[w.pos]
	w.last = &row
	w.pos++
}

// walk joins two sides by id and calls one for the rows that are on one side only and both for the rows on both.
func walk[R any](ctx context.Context, a, b *pairWalker[R], id func(R) string, one func(old, now *R) error) error {
	for {
		x, err := a.peek(ctx)
		if err != nil {
			return err
		}
		y, err := b.peek(ctx)
		if err != nil {
			return err
		}
		switch {
		case x == nil && y == nil:
			return nil
		case y == nil || x != nil && id(*x) < id(*y):
			err = one(x, nil)
			a.pop()
		case x == nil || id(*y) < id(*x):
			err = one(nil, y)
			b.pop()
		default:
			err = one(x, y)
			a.pop()
			b.pop()
		}
		if err != nil {
			return err
		}
	}
}

func (d *differ) objects(ctx context.Context) error {
	side := func(r *read) *pairWalker[graph.ObjectRow] {
		return &pairWalker[graph.ObjectRow]{fetch: func(ctx context.Context, last *graph.ObjectRow) ([]graph.ObjectRow, error) {
			var after graph.ObjectID
			if last != nil {
				after = last.ID
			}
			return r.snap.ScanObjects(ctx, after, scanPage)
		}}
	}
	return walk(ctx, side(d.rFrom), side(d.rTo), func(r graph.ObjectRow) string { return r.ID.String() },
		func(old, now *graph.ObjectRow) error { return d.object(old, now) })
}

func (d *differ) object(old, now *graph.ObjectRow) error {
	change := changeOf(old != nil, now != nil, func() bool { return old.ContentHash != now.ContentHash })
	if change == "" || !d.want[change] {
		return nil
	}
	row, r := now, d.rTo
	if row == nil {
		row, r = old, d.rFrom
	}
	info := d.e.types.byNo[row.TypeNo]
	if info == nil || d.in.Type != "" && d.in.Type != info.typ.Name {
		return nil
	}
	dec := d.e.judge(r, *row)
	if old != nil && now != nil {
		dec = lowest(dec, d.e.judge(d.rFrom, *old))
	}
	if !dec.Visible {
		d.rTo.hid.reached[row.ID.String()] = true
		return nil
	}
	it := DiffItem{Entity: DiffObject, ID: row.ID.String(), Type: info.typ.Name, Change: change, DisplayName: row.Name}
	if change == DiffChanged {
		if old.Name != now.Name {
			it.Fields = append(it.Fields, DiffField{"display_name", old.Name, now.Name})
		}
		it.Attributes = d.e.attributeChanges(old.Attrs, now.Attrs, dec)
	}
	d.add(it)
	return nil
}

func (d *differ) links(ctx context.Context) error {
	side := func(r *read) *pairWalker[graph.LinkRow] {
		return &pairWalker[graph.LinkRow]{fetch: func(ctx context.Context, last *graph.LinkRow) ([]graph.LinkRow, error) {
			var after graph.LinkID
			if last != nil {
				after = last.ID
			}
			return r.snap.ScanLinks(ctx, after, scanPage)
		}}
	}
	return walk(ctx, side(d.rFrom), side(d.rTo), func(r graph.LinkRow) string { return r.ID.String() },
		func(old, now *graph.LinkRow) error { return d.link(ctx, old, now) })
}

func (d *differ) link(ctx context.Context, old, now *graph.LinkRow) error {
	change := changeOf(old != nil, now != nil, func() bool { return old.ContentHash != now.ContentHash })
	if change == "" || !d.want[change] {
		return nil
	}
	row := now
	if row == nil {
		row = old
	}
	lt, ok := d.e.links[row.TypeNo]
	if !ok || d.in.Type != "" && d.in.Type != lt.Name {
		return nil
	}
	dec, err := d.ends(ctx, *row)
	if err != nil {
		return err
	}
	if !dec.Visible {
		return nil
	}
	it := DiffItem{Entity: DiffLink, ID: row.ID.String(), Type: lt.Name, Change: change, SrcID: row.Src.String(), DstID: row.Dst.String()}
	if change == DiffChanged {
		if old.Grade != now.Grade {
			it.Fields = append(it.Fields, DiffField{"grade", string(old.Grade), string(now.Grade)})
		}
		if old.Basis != now.Basis {
			it.Fields = append(it.Fields, DiffField{"basis", string(old.Basis), string(now.Basis)})
		}
		it.Attributes = d.e.attributeChanges(old.Attrs, now.Attrs, dec)
	}
	d.add(it)
	return nil
}

// ends judges the two ends of a link: it is seen only when both are, and its values are readable up to the lower cap. An end
// that is gone from the later version is read in the earlier one; an end in neither is not seen.
func (d *differ) ends(ctx context.Context, l graph.LinkRow) (Decision, error) {
	out := Decision{Visible: true, Cap: model.SensitivityConfidential}
	for _, id := range []graph.ObjectID{l.Src, l.Dst} {
		v, err := d.e.object(ctx, d.rTo, id)
		if err != nil {
			return out, err
		}
		if !v.ok {
			if v, err = d.e.object(ctx, d.rFrom, id); err != nil {
				return out, err
			}
		}
		if !v.ok {
			return Decision{}, nil
		}
		if !v.dec.Visible {
			d.rTo.hid.reached[id.String()] = true
		}
		out = lowest(out, v.dec)
	}
	return out, nil
}

// lowest is the decision that allows the least of two.
func lowest(a, b Decision) Decision {
	if !a.Visible || !b.Visible {
		return Decision{}
	}
	if SensitivityRank(b.Cap) < SensitivityRank(a.Cap) {
		a.Cap = b.Cap
	}
	return a
}

// changeOf says what happened to an entity from its presence on the two sides; differs is asked when it is on both.
func changeOf(before, after bool, differs func() bool) string {
	switch {
	case !before:
		return DiffAdded
	case !after:
		return DiffRetired
	case differs():
		return DiffChanged
	}
	return ""
}

// add counts an item and puts it on the page when it falls there.
func (d *differ) add(it DiffItem) {
	count := &d.counts.Objects
	if it.Entity == DiffLink {
		count = &d.counts.Links
	}
	switch it.Change {
	case DiffAdded:
		count.Added++
	case DiffChanged:
		count.Changed++
	default:
		count.Retired++
	}
	d.total++
	if d.in.Shape != ShapeItems || it.key() <= d.after {
		return
	}
	if len(d.items) == d.in.Limit {
		d.more = true
		return
	}
	d.items = append(d.items, it)
}

// attributeChanges lists the attributes that differ between the two states of an entity, by attribute number.
func (e *Engine) attributeChanges(old, now map[int]graph.Attr, dec Decision) []DiffAttribute {
	nos := map[int]bool{}
	for no := range old {
		nos[no] = true
	}
	for no := range now {
		nos[no] = true
	}
	sorted := make([]int, 0, len(nos))
	for no := range nos {
		sorted = append(sorted, no)
	}
	sort.Ints(sorted)
	var out []DiffAttribute
	for _, no := range sorted {
		ref, known := e.reg.PropertyByNo(no)
		if !known {
			continue // a number the model does not know yet: the row is newer than the model, as in get
		}
		a, had := old[no]
		b, has := now[no]
		if had && has && reflect.DeepEqual(a.Value, b.Value) && a.Grade == b.Grade && a.Basis == b.Basis {
			continue
		}
		at := DiffAttribute{Name: ref.Property.Name, Change: DiffChanged}
		switch {
		case !had:
			at.Change = DiffAdded
		case !has:
			at.Change = "removed"
		}
		if had {
			at.Before, at.BeforeGrade, at.BeforeBasis = a.Value, string(a.Grade), string(a.Basis)
		}
		if has {
			at.After, at.AfterGrade, at.AfterBasis = b.Value, string(b.Grade), string(b.Basis)
		}
		if had && has && reflect.DeepEqual(a.Value, b.Value) {
			at.GradeChanged = true
		}
		if SensitivityRank(ref.Property.EffectiveSensitivity()) > SensitivityRank(dec.Cap) {
			at.Masked, at.Before, at.After = true, nil, nil
		}
		out = append(out, at)
	}
	return out
}

// Versions lists the sealed versions of a KG, oldest first (the versions query, kg-queries.md 3).
func (e *Engine) Versions(ctx context.Context, ref string) (graph.KG, []graph.Version, error) {
	kg, err := e.src.GetKG(ctx, ref)
	if err != nil {
		return kg, nil, err
	}
	vs, err := e.src.Versions(ctx, kg.ID)
	if err != nil {
		return kg, nil, err
	}
	sort.Slice(vs, func(i, j int) bool { return vs[i].No < vs[j].No })
	return kg, vs, nil
}
