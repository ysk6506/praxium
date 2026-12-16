package kgsql

import (
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// findRows is what the rows of the statement of find say: the counts by type and, with the shape items, the items with the values of the keys each is ordered by.
type findRows struct {
	counts map[string]int
	total  int
	items  []query.FindItem
	vals   []query.CursorTexts
}

// findRows reads the rows: the counts, and the items, of which the first limit carry the attributes asked for.
func (r *Reader) findRows(f *frame, p *findPlan, rows [][]any, use *query.Usage) (*findRows, error) {
	out := &findRows{counts: map[string]int{}}
	width := len(p.sorts)
	for _, row := range rows {
		if text(row[0]) == "t" {
			out.total += int(whole(row[2]))
			continue
		}
		name := r.ix.typeOfView(text(row[1]))
		if text(row[0]) == "c" {
			n := int(whole(row[2]))
			out.counts[name] += n
			out.total += n
			continue
		}
		it := query.FindItem{ObjectID: text(row[4]), ObjectType: name, DisplayName: text(row[5]), MatchedOn: matchedOn(p)}
		if len(out.items) < f.c.Limit {
			if err := r.findAttributes(f, p, &it, r.ix.byView[text(row[1])], row[7+width], use); err != nil {
				return nil, err
			}
		}
		var sv query.CursorTexts
		if err := document(row[6+width], &sv); err != nil {
			return nil, kernel.Wrap(kernel.CodeInternal, err, "the sort values of an item do not parse")
		}
		out.items = append(out.items, it)
		out.vals = append(out.vals, sv)
	}
	return out, nil
}

// page cuts the items to the page (the statement read one more to tell whether more follow) and says so in the completeness, with the cursor of the next page.
func (o *findRows) page(limit int, generation int64, fp string, width int, rc query.ResultComplete) ([]query.FindItem, query.ResultComplete) {
	items := o.items
	if len(items) > limit {
		items = items[:limit]
		reason := "limit"
		rc.Truncated, rc.Reason = true, &reason
		next := query.Cursor{Gen: generation, Query: fp, After: items[len(items)-1].ObjectID}
		if width > 0 {
			next.Vals = o.vals[limit-1]
		}
		text := next.Encode()
		rc.NextCursor = &text
	}
	if items == nil {
		items = []query.FindItem{}
	}
	rc.Returned = len(items)
	return items, rc
}

// findAttributes puts the attributes the question asked for on an item, from the detail of the object: those of the property names alone, so only they count as
// read.
func (r *Reader) findAttributes(f *frame, p *findPlan, it *query.FindItem, info *typeInfo, detail any, use *query.Usage) error {
	if p.fields == nil || info == nil {
		return nil
	}
	attrs, _, err := r.attributes(f, info, detail, use, p.fields)
	it.Attributes = attrs
	return err
}
