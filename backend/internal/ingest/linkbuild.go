package ingest

import (
	"sort"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// tidyKey is the form of one cell of a key that the condition compares: trimmed, and tidied by the key type when the definition has one.
// It is false when the cell is empty or does not fit the value type: such a row makes no link and it is no problem (a row may have no rack).
func (lp *linkPlan) tidyKey(cell string) (string, bool) {
	cell = strings.TrimSpace(cell)
	if cell == "" {
		return "", false
	}
	if !lp.keyType.IsZero() {
		v, err := model.NormalizeValue(lp.keyType, cell)
		if err != nil || v == "" {
			return "", false
		}
		cell = v
	}
	return cell, true
}

// slotText is the form of a slot that is compared: a position in a rack written U12, u12, 012 or 12 is 12; any other text is as it is.
func slotText(cell string) (string, bool) {
	cell = strings.TrimSpace(cell)
	if cell == "" {
		return "", false
	}
	digits := strings.TrimLeft(cell, "Uu")
	if n, err := strconv.ParseInt(digits, 10, 64); err == nil {
		return strconv.FormatInt(n, 10), true
	}
	return cell, true
}

// linkKey is the key a row has for one side of the definition, "from" or "to", or false when a cell of it is empty or does not fit the
// value type: such a row makes no link and it is no problem (a row may have no rack). The condition decides what the key is: for
// same_key the tidied cells of the columns; for slot_matches the same with the slot tidied as a position; for in_list the key a listed
// row of the From feed leads to (a row whose key is not listed has none), and the tidied cell of the To feed.
func (lp *linkPlan) linkKey(row Row, side string) (string, bool) {
	columns := lp.def.From.Columns
	if side == "to" {
		columns = lp.def.To.Columns
	}
	parts := make([]string, len(columns))
	for i, c := range columns {
		var ok bool
		if c == KeyColumn && lp.cond != nil {
			parts[i], ok = row.Key, row.Key != ""
		} else if lp.def.Condition == ConditionSlotMatches && i == 1 {
			parts[i], ok = slotText(row.Fields[c])
		} else {
			parts[i], ok = lp.tidyKey(row.Fields[c])
		}
		if !ok {
			return "", false
		}
	}
	if lp.def.Condition == ConditionInList && side == "from" {
		if !lp.listed[parts[0]] || lp.target == "" {
			return "", false
		}
		return lp.target, true
	}
	return strings.Join(parts, keySep), true
}

// buildLinks makes the links of every link definition from the rows that became objects (pipeline.md 5.2): a link
// goes from the object of a row of the From feed to the object of the row of the To feed with the same key. A key
// no row of the To feed has, or one that two different objects have, makes no link and is reported.
func (d *derivation) buildLinks() error {
	for _, lp := range d.p.links {
		index := map[string]map[string]bool{}
		for _, row := range d.rows[lp.to.feed.Dataset] {
			obj, ok := d.rowObj[lp.to.feed.ID][row.Key]
			if !ok {
				continue
			}
			if k, ok := lp.linkKey(row, "to"); ok {
				if index[k] == nil {
					index[k] = map[string]bool{}
				}
				index[k][obj] = true
			}
		}
		if err := d.linksFrom(lp, index); err != nil {
			return err
		}
	}
	return nil
}

// linksFrom makes the links of a definition from the rows of its From feed. A row a rule filtered out makes none (ADR-0170).
func (d *derivation) linksFrom(lp *linkPlan, index map[string]map[string]bool) error {
	for _, row := range d.rows[lp.from.feed.Dataset] {
		src, ok := d.rowObj[lp.from.feed.ID][row.Key]
		if !ok {
			continue
		}
		k, ok := lp.linkKey(row, "from")
		if !ok {
			continue
		}
		if err := d.link(lp, row, src, index[k]); err != nil {
			return err
		}
	}
	return nil
}

// grade is the evidence grade of the links of a definition: the lowest grade of the feeds it reads, since a link is
// no more certain than the rows it was made from (pipeline.md 5.3: the grade of a derived link is the lowest of the
// inputs). A feed marked approximate gives assumed, so a link made from its rows is assumed too (ADR-0052).
func (lp *linkPlan) grade() model.Grade { return model.Lowest(lp.from.grade, lp.to.grade) }

// missingTarget says which value was looked for, in which column of this row and in which column of the other
// dataset, so the one who reads it can see whether the value is misspelt or the other file lacks the row.
func (lp *linkPlan) missingTarget(toDS string, row Row) string {
	if lp.def.Condition == ConditionInList {
		return "no row of " + toDS + " has the key " + strconv.Quote(lp.def.Target) + " in its column " + lp.def.To.Columns[0] +
			", which the list of " + strings.Join(lp.def.From.Columns, ", ") + " leads to; a misspelt target, or the row is missing in that file"
	}
	vals := make([]string, len(lp.def.From.Columns))
	for i, c := range lp.def.From.Columns {
		vals[i] = strconv.Quote(strings.TrimSpace(row.Fields[c]))
	}
	return "no row of " + toDS + " has the value " + strings.Join(vals, ", ") + " of column " + strings.Join(lp.def.From.Columns, ", ") +
		" in its column " + strings.Join(lp.def.To.Columns, ", ") + "; a misspelt value, or the row is missing in that file"
}

func (d *derivation) link(lp *linkPlan, row Row, src string, targets map[string]bool) error {
	fromDS, toDS := d.p.roots[lp.from.feed.Dataset], d.p.roots[lp.to.feed.Dataset]
	switch len(targets) {
	case 0:
		kind, reason := lp.targetProblem(toDS, row)
		d.problem(kind, fromDS, lp.def.ID, row, reason)
		return nil
	case 1:
	default:
		d.problem(ProblemLinkAmbiguous, fromDS, lp.def.ID, row, "rows of "+toDS+" with this key are different objects")
		return nil
	}
	var dst string
	for t := range targets {
		dst = t
	}
	srcID, err := parseObject(src)
	if err != nil {
		return err
	}
	dstID, err := parseObject(dst)
	if err != nil {
		return err
	}
	id, err := graph.NewLinkID(lp.lt.ID, srcID, dstID, "")
	if err != nil {
		return err
	}
	ref := d.p.Source.ID + "/" + fromDS + "/" + strings.ReplaceAll(row.Key, keySep, "|")
	attrs, left := lp.attrValues(row, ref)
	next := desiredLink{from: srcID, dataset: fromDS, row: row, defID: lp.def.ID, left: left, up: graph.LinkUpsert{Type: lp.lt.ID, Src: srcID, Dst: dstID,
		Grade: lp.grade(), Basis: lp.basis, Attrs: attrs, SourceRefs: []string{ref}}}
	if prev, again := d.links[id.String()]; again {
		d.linkMadeAgain(prev, next)
	}
	d.links[id.String()] = next
	return nil
}

// checkCardinality drops the links that would give an object more links of a type than a binding allows on its :1
// side. The graph refuses a batch that has one, and a bad row of a source must not stop the others, so the later
// link (in the order of the link id) is set aside and reported.
func (d *derivation) checkCardinality() {
	type end struct{ lt, obj string }
	perFrom, perTo := map[end]string{}, map[end]string{}
	ids := make([]string, 0, len(d.links))
	for id := range d.links {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		l := d.links[id]
		b, ok := d.bindingOf(l.up)
		if !ok {
			continue
		}
		out, in := string(b.Cardinality) == "N:1" || string(b.Cardinality) == "1:1", string(b.Cardinality) == "1:N" || string(b.Cardinality) == "1:1"
		fe, te := end{l.up.Type.String(), l.up.Src.String()}, end{l.up.Type.String(), l.up.Dst.String()}
		if (out && perFrom[fe] != "") || (in && perTo[te] != "") {
			d.problem(ProblemCardinality, l.dataset, "", l.row, d.cardinalityReason(l, b))
			delete(d.links, id)
			continue
		}
		if out {
			perFrom[fe] = id
		}
		if in {
			perTo[te] = id
		}
	}
}

// cardinalityReason names the link by the objects and the link type, not by their ids.
func (d *derivation) cardinalityReason(l desiredLink, b model.Binding) string {
	name := l.up.Type.String()
	if lt, ok := d.p.reg.LinkType(l.up.Type); ok {
		name = lt.Name
	}
	return "the link " + name + " from " + d.objects[l.up.Src.String()].nameFall + " to " + d.objects[l.up.Dst.String()].nameFall +
		" would break the cardinality " + string(b.Cardinality) + ", so it was not made (the object already has such a link from another row)"
}

func (d *derivation) bindingOf(u graph.LinkUpsert) (model.Binding, bool) {
	from, to := d.objects[u.Src.String()], d.objects[u.Dst.String()]
	if from == nil || to == nil {
		return model.Binding{}, false
	}
	return d.p.reg.BindingFor(from.typ.ID, to.typ.ID, u.Type)
}
