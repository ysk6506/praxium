package query

import (
	"context"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// findHit is a matching row the page may hold, with the values of the keys it is ordered by.
type findHit struct {
	row     graph.ObjectRow
	matched []string
	vals    []sortVal
}

// findScan is the state of one pass over the snapshot: the counts of every match, and the first rows after the cursor in the order of the sort (one more than
// the page holds, to tell whether more follow), so the pass holds the page and not the matches.
type findScan struct {
	counts map[string]int
	hits   []findHit
	total  int
	limit  int
	paged  bool
	sorts  []sortPlan
	// after is the object id the page goes on after, and afterVals the values of the keys of the item it stands after (nil for the first page).
	after     string
	afterVals []sortVal
	hasCursor bool
}

// runFind makes one pass over the snapshot and answers the page the cursor stands before.
func (e *Engine) runFind(ctx context.Context, r *read, p *findPlan, fp string, fields []string, wantCounts bool) (FindData, ResultComplete, error) {
	sc, err := newFindScan(r, p)
	if err != nil {
		return FindData{}, ResultComplete{}, err
	}
	if err := e.scanAll(ctx, r, p, sc); err != nil {
		return FindData{}, ResultComplete{}, err
	}
	more := len(sc.hits) > sc.limit
	if more {
		sc.hits = sc.hits[:sc.limit]
	}
	items, err := e.findItems(ctx, r, p, sc.hits)
	if err != nil {
		return FindData{}, ResultComplete{}, err
	}
	data := FindData{CountsByType: sortedCounts(sc.counts), HasCounts: wantCounts, Items: items}
	for i := range data.CountsByType {
		data.CountsByType[i].Count, data.CountsByType[i].CountRelation = CapTotal(data.CountsByType[i].Count, DefaultTotalCap)
	}
	if !data.HasCounts {
		data.CountsByType = nil
	}
	if sc.paged && data.Items == nil {
		data.Items = []FindItem{}
	}
	total, relation := CapTotal(sc.total, DefaultTotalCap)
	rc := ResultComplete{Total: total, TotalRelation: relation, Returned: len(items)}
	if more {
		reason := "limit"
		rc.Truncated, rc.Reason = true, &reason
		text := findCursor(r, fp, sc.hits[len(sc.hits)-1])
		rc.NextCursor = &text
	}
	return data, rc, nil
}

// newFindScan starts the pass: where the page goes on after, when the question has a cursor, and the values of the keys of the item it stands after.
func newFindScan(r *read, p *findPlan) (*findScan, error) {
	sc := &findScan{counts: map[string]int{}, limit: r.c.Limit, paged: r.c.Shape == ShapeItems, sorts: p.sorts}
	if r.cur == nil {
		return sc, nil
	}
	sc.hasCursor, sc.after = true, r.cur.After
	if len(p.sorts) == 0 {
		return sc, nil
	}
	if len(r.cur.Vals) != len(p.sorts) {
		return nil, kernel.Errorf(CodeCursorInvalid, "the cursor is not one this query issued")
	}
	for i, sp := range p.sorts {
		sc.afterVals = append(sc.afterVals, valOfCursor(r.cur.Vals[i], sp.class))
	}
	return sc, nil
}

// scanAll judges every object of the snapshot, a page of the store at a time.
func (e *Engine) scanAll(ctx context.Context, r *read, p *findPlan, sc *findScan) error {
	var after graph.ObjectID
	for {
		page, err := r.snap.ScanObjects(ctx, after, scanPage)
		if err != nil {
			return err
		}
		for _, row := range page {
			after = row.ID
			e.scanRow(r, p, sc, row)
		}
		if len(page) < scanPage {
			return nil
		}
	}
}

// findCursor is the cursor of the page that goes on after the hit: the object and the values of the keys it is ordered by.
func findCursor(r *read, fp string, last findHit) string {
	next := cursor{Gen: r.info.Generation, Seq: r.info.Seq, Version: versionOf(r.info), Query: fp, After: last.row.ID.String()}
	for _, v := range last.vals {
		next.Vals = append(next.Vals, v.cursorText())
	}
	return next.encode()
}

// findItems makes the items of the page; the attributes asked for are read for them alone, so only those count as read.
func (e *Engine) findItems(ctx context.Context, r *read, p *findPlan, hits []findHit) ([]FindItem, error) {
	var items []FindItem
	for _, h := range hits {
		info := e.types.byNo[h.row.TypeNo]
		it := FindItem{ObjectID: h.row.ID.String(), ObjectType: info.typ.Name, DisplayName: h.row.Name, MatchedOn: h.matched}
		if p.fields != nil {
			attrs, err := e.attributes(ctx, r, info, visible{row: h.row, ok: true, dec: e.judge(r, h.row)}, p.fields)
			if err != nil {
				return nil, err
			}
			it.Attributes = attrs
		}
		r.use.Add(h.row.MinGrade, "", "", "")
		items = append(items, it)
	}
	return items, nil
}

// scanRow judges one row: whether it matches, whether the caller may see it, and whether it falls on the page.
func (e *Engine) scanRow(r *read, p *findPlan, sc *findScan, row graph.ObjectRow) {
	matched, ok := e.matchFind(r, p, row)
	if !ok {
		return
	}
	dec := e.judge(r, row)
	if !dec.Visible {
		r.hid.reached[row.ID.String()] = true
		return
	}
	sc.total++
	info := e.types.byNo[row.TypeNo]
	sc.counts[info.typ.Name]++
	if !sc.paged {
		return
	}
	hit := findHit{row: row, matched: matched}
	for _, sp := range sc.sorts {
		hit.vals = append(hit.vals, e.sortValue(r, sp, row, info, dec.Cap))
	}
	if sc.hasCursor && sc.compare(hit.vals, row.ID.String(), sc.afterVals, sc.after) <= 0 {
		return
	}
	at := sort.Search(len(sc.hits), func(i int) bool {
		return sc.compare(sc.hits[i].vals, sc.hits[i].row.ID.String(), hit.vals, row.ID.String()) > 0
	})
	if at > sc.limit {
		return
	}
	sc.hits = append(sc.hits, findHit{})
	copy(sc.hits[at+1:], sc.hits[at:])
	sc.hits[at] = hit
	if len(sc.hits) > sc.limit+1 {
		sc.hits = sc.hits[:sc.limit+1]
	}
}

// compare orders two rows by the keys of the sort and then by the object id.
func (sc *findScan) compare(a []sortVal, aid string, b []sortVal, bid string) int {
	for i, sp := range sc.sorts {
		if c := a[i].cmp(b[i], sp.key.Desc); c != 0 {
			return c
		}
	}
	return strings.Compare(aid, bid)
}

// sortValue is the value of a key for a row. An attribute the caller may not read of this object (above the cap of the object) or that is not of the view has no
// value, so the order tells nothing of it.
func (e *Engine) sortValue(r *read, sp sortPlan, row graph.ObjectRow, info *typeInfo, cap model.Sensitivity) sortVal {
	switch sp.key.Field {
	case SortObjectID:
		return textVal(row.ID.String())
	case SortDisplayName:
		return textVal(row.Name)
	case SortObjectType:
		return textVal(info.typ.Name)
	}
	spec, ok := sp.byType[row.TypeNo]
	if !ok {
		return nullVal()
	}
	a, has := row.Attrs[spec.no]
	if !has || !r.designed(a.Basis) || SensitivityRank(spec.prop.EffectiveSensitivity()) > SensitivityRank(cap) {
		return nullVal()
	}
	if sp.class == SortNumber {
		return numberVal(valueText(a.Value))
	}
	return textVal(valueText(a.Value))
}
