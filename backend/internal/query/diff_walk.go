package query

import (
	"context"
	"reflect"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The pass over two versions that makes the difference (diff.go): the walk of two sides by id, the judging of what the caller may
// read and the comparison of attributes.

// differ is one pass over the two versions.
type differ struct {
	e          *Engine
	in         DiffInput
	fp         string
	want       map[string]bool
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
		at := attributeChange(ref.Property.Name, a, had, b, has)
		if SensitivityRank(ref.Property.EffectiveSensitivity()) > SensitivityRank(dec.Cap) {
			// what the caller may not read says nothing of the value, not even that it stayed the same (grade_changed) or what grade and basis it
			// had: those are of the value, and a caller whose limit is below the sensitivity of the attribute reads none of them (REQ-1236)
			at = DiffAttribute{Name: at.Name, Change: at.Change, Masked: true}
		}
		out = append(out, at)
	}
	return out
}

// attributeChange is the change of one attribute from the state before (had) to the state after (has).
func attributeChange(name string, a graph.Attr, had bool, b graph.Attr, has bool) DiffAttribute {
	at := DiffAttribute{Name: name, Change: DiffChanged}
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
	at.GradeChanged = had && has && reflect.DeepEqual(a.Value, b.Value)
	return at
}
