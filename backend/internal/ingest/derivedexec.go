package ingest

import (
	"strconv"
	"strings"
	"time"
)

// The operations that make a derived dataset (REQ-115, ADR-0196). Each reads its spools in order, so the rows it makes do not depend on the order the
// rows came in or on how they were cut into pages, and the memory it takes is the rows of one key (the other side of a join, a group of a pivot or a
// dedupe), never the rows of the dataset. The key of a row it makes is a function of the keys of the rows it is made of, so the same input makes the
// same rows with the same keys in every run.

// splitValues cuts a cell at a separator into its values: the spaces at the ends of a value are of no account, an empty value is no value, and a value that
// comes twice is one.
func splitValues(cell, sep string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(cell, sep) {
		part = strings.TrimSpace(part)
		if part == "" || seen[part] {
			continue
		}
		seen[part] = true
		out = append(out, part)
	}
	return out
}

// makeExpand makes a row of every value of the cell of a row. A row whose cell has no value makes none.
func (d *deriver) makeExpand(spec *derivedSpec, emit func(derivedRow) error) error {
	op, in := spec.op, spec.inputs[0]
	at := colIndex(in.cols)[op.Column]
	out := colIndex(spec.out)
	stat := &d.counts[spec.id].Inputs[0]
	return d.uniqueRows(spec, 0, func(r spoolRec) error {
		parts := splitValues(r.cells[at], op.Separator)
		if len(parts) == 0 {
			stat.drop(DropNoValue, 1)
			return nil
		}
		stat.Through++
		for _, part := range parts {
			cells := make([]string, len(spec.out))
			for i, c := range in.cols {
				cells[out[c]] = r.cells[i]
			}
			target := op.Column
			if len(op.Into) == 1 {
				target = op.Into[0]
			}
			cells[out[target]] = part
			if err := emit(derivedRow{key: r.key + keySep + part, cells: cells}); err != nil {
				return err
			}
		}
		return nil
	})
}

// makeUnion puts the rows of the inputs one after the other, each under the number of its input so that two inputs never give one key twice.
func (d *deriver) makeUnion(spec *derivedSpec, emit func(derivedRow) error) error {
	for i, in := range spec.inputs {
		stat := &d.counts[spec.id].Inputs[i]
		err := d.uniqueRows(spec, i, func(r spoolRec) error {
			stat.Through++
			return emit(derivedRow{key: strconv.Itoa(i) + keySep + r.key, cells: reorder(r.cells, in.cols, spec.out)})
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// orderCompare orders two cells of the column a dedupe orders by: numbers by their value, times by the instant, anything else by its text.
func orderCompare(a, b string) int {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if x, err := strconv.ParseFloat(a, 64); err == nil {
		if y, err := strconv.ParseFloat(b, 64); err == nil {
			switch {
			case x < y:
				return -1
			case x > y:
				return 1
			}
			return 0
		}
	}
	if x, ok := parseInstant(a); ok {
		if y, ok := parseInstant(b); ok {
			return x.Compare(y)
		}
	}
	return strings.Compare(a, b)
}

func parseInstant(text string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, text); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// groups reads a spool in the order of its sort key and gives each stretch of rows with one sort key to each.
func groups(sp *spool, each func(sortKey string, rows []spoolRec) error, limit int) error {
	src, err := sp.open()
	if err != nil {
		return err
	}
	defer src.close()
	p := newPeeked(src)
	var rows []spoolRec
	for {
		head, ok := p.head()
		if !ok {
			return p.err
		}
		rows = rows[:0]
		for {
			next, more := p.head()
			if !more || next.sort != head.sort {
				break
			}
			if len(rows) >= limit {
				return &incompleteMaking{reason: "more than " + strconv.Itoa(limit) + " rows have the same key " + strconv.Quote(clip(strings.ReplaceAll(head.sort, keySep, "|"), idClipAt)) + ", more than a derived dataset holds at once"}
			}
			rows = append(rows, p.take())
		}
		if err := each(head.sort, rows); err != nil {
			return err
		}
	}
}

// makeDedupe makes one row of the rows that are the same in the columns it names: the one that is greatest (keep last) or least (keep first) in the
// column it orders by, and when two are the same in it the one whose key is later (or earlier).
func (d *deriver) makeDedupe(spec *derivedSpec, emit func(derivedRow) error) error {
	op, in := spec.op, spec.inputs[0]
	idx := colIndex(in.cols)
	keyAt := placesOf(idx, op.Columns)
	orderAt := -1
	if op.OrderBy != "" {
		orderAt = idx[op.OrderBy]
	}
	last := op.Keep != KeepFirst
	stat := &d.counts[spec.id].Inputs[0]
	sp, err := d.resorted(spec, 0, func(c []string) string { j, _ := textsOf(c, keyAt); return j })
	if err != nil {
		return err
	}
	defer sp.remove()
	better := func(a, b spoolRec) bool {
		c := 0
		if orderAt >= 0 {
			c = orderCompare(a.cells[orderAt], b.cells[orderAt])
		}
		if c == 0 {
			c = strings.Compare(a.key, b.key)
		}
		if last {
			return c > 0
		}
		return c < 0
	}
	return groups(sp, func(sortKey string, rows []spoolRec) error {
		best := rows[0]
		for _, r := range rows[1:] {
			if better(r, best) {
				best = r
			}
		}
		stat.Through++
		stat.drop(DropDuplicate, len(rows)-1)
		return emit(derivedRow{key: sortKey, cells: best.cells})
	}, d.group)
}

// maxPivotNotes is how many values a pivot does not list are told one by one; the rest are counted.
const maxPivotNotes = 100

// makePivot makes one row of the rows that have the same group_by columns, with the value of value_column of each listed value in the column of it. A
// row whose value is not listed makes nothing and is told as a line that could not be read: the columns of a pivot are the ones the definition lists. Of two
// rows of one group with one value the one whose key is later is used.
func (d *deriver) makePivot(spec *derivedSpec, emit func(derivedRow) error, note func(Table)) error {
	op, in := spec.op, spec.inputs[0]
	idx := colIndex(in.cols)
	groupAt, pivotAt, valueAt := placesOf(idx, op.GroupBy), idx[op.PivotColumn], idx[op.ValueColumn]
	listed := make(map[string]int, len(op.PivotValues))
	for j, v := range op.PivotValues {
		listed[strings.TrimSpace(v)] = j
	}
	stat := &d.counts[spec.id].Inputs[0]
	sp, err := d.resorted(spec, 0, keyedBy(groupAt))
	if err != nil {
		return err
	}
	defer sp.remove()
	told, skipped := 0, 0
	return groups(sp, func(sortKey string, rows []spoolRec) error {
		if sortKey == "" {
			stat.drop(DropNoKey, len(rows))
			return nil
		}
		cells := make([]string, len(spec.out))
		for i, a := range groupAt {
			cells[i] = rows[0].cells[a]
		}
		winner := make([]*spoolRec, len(op.PivotValues))
		for i := range rows {
			r := &rows[i]
			j, ok := listed[strings.TrimSpace(r.cells[pivotAt])]
			if !ok {
				stat.drop(DropNotListed, 1)
				d.noteNotListed(spec, r, note, &told, &skipped)
				continue
			}
			if winner[j] != nil {
				stat.drop(DropDuplicateCell, 1)
				if r.key < winner[j].key {
					continue
				}
			}
			winner[j] = r
		}
		made := false
		for j, w := range winner {
			if w == nil {
				continue
			}
			made = true
			stat.Through++
			cells[len(groupAt)+j] = w.cells[valueAt]
		}
		if !made {
			return nil
		}
		return emit(derivedRow{key: sortKey[1:], cells: cells})
	}, d.group)
}

// noteNotListed tells a row whose value a pivot does not list, as a line that could not be read; after maxPivotNotes of them they are only counted.
func (d *deriver) noteNotListed(spec *derivedSpec, r *spoolRec, note func(Table), told, skipped *int) {
	if *told >= maxPivotNotes {
		*skipped++
		note(Table{Skipped: map[string]int{DropNotListed: 1}})
		return
	}
	*told++
	note(Table{Unreadable: []Unreadable{{Where: "refinement " + spec.ref, Reason: "the value " + strconv.Quote(clip(r.cells[colIndex(spec.inputs[0].cols)[spec.op.PivotColumn]], idClipAt)) +
		" of column " + spec.op.PivotColumn + " is not in the values of the pivot, so the row " + strconv.Quote(clip(strings.ReplaceAll(r.key, keySep, "|"), idClipAt)) + " was not used"}}})
}

// joinRight is a row of the right side of a merge that is held for the rows of the left side that have its key, and whether one of them used it.
type joinRight struct {
	rec  spoolRec
	used bool
}

// joinRows merges two inputs of a derived dataset that are ordered by a key (the resorted spools of a pass): for each row of the left side, in order, it
// calls onLeft with the rows of the right side that have the same key (none when there are none, and for a row of the left side that has no key). onLeft
// says whether the row made a row and, when it did not, why. The rows of the right side that are held are one key's worth; the rest go by. What the two sides did
// is counted for the dataset: a row of the right side made a row when onLeft marked it used.
func (d *deriver) joinRows(spec *derivedSpec, ls, rs *spool, onLeft func(l spoolRec, group []*joinRight) (made bool, reason string, err error)) error {
	lsrc, err := ls.open()
	if err != nil {
		return err
	}
	defer lsrc.close()
	rsrc, err := rs.open()
	if err != nil {
		return err
	}
	defer rsrc.close()
	j := &joiner{d: d, spec: spec, L: newPeeked(lsrc), R: newPeeked(rsrc), ln: &d.counts[spec.id].Inputs[0], rn: &d.counts[spec.id].Inputs[1]}
	for {
		l, ok := j.L.head()
		if !ok {
			break
		}
		if l.sort == "" || len(j.group) == 0 || j.groupKey != l.sort {
			if err := j.regroup(l.sort); err != nil {
				return err
			}
		}
		j.L.take()
		made, reason, err := onLeft(l, j.group)
		if err != nil {
			return err
		}
		j.count(l, made, reason)
	}
	return j.finish()
}

// finish counts the rows of the right side that are left and gives the error of a side that could not be read to its end.
func (j *joiner) finish() error {
	j.flush()
	for {
		if _, ok := j.R.head(); !ok {
			break
		}
		j.lonely(j.R.take())
	}
	if j.L.err != nil {
		return j.L.err
	}
	return j.R.err
}

// joiner is the state of a merge of two inputs: the rows of the right side that have the key being looked at.
type joiner struct {
	d      *deriver
	spec   *derivedSpec
	L, R   *peeked
	ln, rn *DeriveInput
	group  []*joinRight
	// groupKey is the key the group is of.
	groupKey string
}

// flush counts the rows of the group as used or not and empties it.
func (j *joiner) flush() {
	for _, g := range j.group {
		if g.used {
			j.rn.Through++
		} else {
			j.rn.drop(DropNoMatch, 1)
		}
	}
	j.group = j.group[:0]
}

// lonely counts a row of the right side that no row of the left side has the key of.
func (j *joiner) lonely(r spoolRec) {
	if r.sort == "" {
		j.rn.drop(DropNoKey, 1)
	} else {
		j.rn.drop(DropNoMatch, 1)
	}
}

// regroup moves to the rows of the right side that have the key: those before it have no row of the left side, and those of the key are held (none for a row of
// the left side that has no key).
func (j *joiner) regroup(key string) error {
	j.flush()
	for {
		r, ok := j.R.head()
		if !ok || r.sort >= key {
			break
		}
		j.lonely(j.R.take())
	}
	j.groupKey = key
	for key != "" {
		r, ok := j.R.head()
		if !ok || r.sort != key {
			break
		}
		if len(j.group) >= j.d.group {
			return &incompleteMaking{reason: "more than " + strconv.Itoa(j.d.group) + " rows of " + j.spec.inputs[1].id + " have the same key, more than a derived dataset holds at once"}
		}
		j.group = append(j.group, &joinRight{rec: j.R.take()})
	}
	return nil
}

// count counts a row of the left side: used, dropped for the reason, or dropped for having no key or no match.
func (j *joiner) count(l spoolRec, made bool, reason string) {
	switch {
	case made:
		j.ln.Through++
	case reason != "":
		j.ln.drop(reason, 1)
	case l.sort == "":
		j.ln.drop(DropNoKey, 1)
	default:
		j.ln.drop(DropNoMatch, 1)
	}
}

// keyedBy makes the order of a pass: a row whose columns have all a value is under "1" and the text of them, and one that has not is under "" (first), the key
// of a row that has none.
func keyedBy(at []int) func(c []string) string {
	return func(c []string) string {
		j, empty := textsOf(c, at)
		if empty {
			return ""
		}
		return "1" + j
	}
}

// makeJoin makes a row of every pair of a row of the left input and a row of the right one with the same values in the columns it matches. For a left join a row
// that has no pair makes a row with empty cells for the right columns. The right rows of one key are held in memory, and the left rows go by one at a time.
func (d *deriver) makeJoin(spec *derivedSpec, emit func(derivedRow) error) error {
	op := spec.op
	left, right := spec.inputs[0], spec.inputs[1]
	li, ri := colIndex(left.cols), colIndex(right.cols)
	lAt, rAt := make([]int, len(op.On)), make([]int, len(op.On))
	for i, p := range op.On {
		lAt[i], rAt[i] = li[p.Left], ri[p.Right]
	}
	takenAt := placesOf(ri, joinTaken(op, right.cols))
	ls, err := d.resorted(spec, 0, keyedBy(lAt))
	if err != nil {
		return err
	}
	defer ls.remove()
	rs, err := d.resorted(spec, 1, keyedBy(rAt))
	if err != nil {
		return err
	}
	defer rs.remove()
	joined := func(l spoolRec, r *spoolRec) derivedRow {
		cells := make([]string, 0, len(spec.out))
		cells = append(cells, l.cells...)
		key := l.key + keySep
		for _, a := range takenAt {
			if r == nil {
				cells = append(cells, "")
			} else {
				cells = append(cells, r.cells[a])
			}
		}
		if r != nil {
			key += r.key
		}
		return derivedRow{key: key, cells: cells}
	}
	return d.joinRows(spec, ls, rs, func(l spoolRec, group []*joinRight) (bool, string, error) {
		if len(group) == 0 {
			if op.Kind == JoinLeft {
				return true, "", emit(joined(l, nil))
			}
			return false, "", nil
		}
		for _, g := range group {
			g.used = true
			if err := emit(joined(l, &g.rec)); err != nil {
				return false, "", err
			}
		}
		return true, "", nil
	})
}
