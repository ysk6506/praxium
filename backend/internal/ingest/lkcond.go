package ingest

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The link conditions that are not a lookup of one key (REQ-116, ADR-0196): in_range (a value is in the range of a row of the To feed), same_parent
// (two rows have the same parent) and follow_link (the row the From row reaches by another link has the key of the To row). A link of such a condition
// is found by looking at rows of two datasets together, which the one-key lookup of the links of the computation cannot do. The compilation turns the
// definition into three things that the rest of the flow already reads: a derived dataset of the pairs (a row of it is a row of the From feed's dataset
// with the key of the row of the To side it is paired with), a feed over it that only adds values and has the identity of the From feed (so a row of the pairs
// is the same object as the row it was made of), and a same_key link definition from that feed. The definition keeps its place in the list, so
// the numbers of the definitions and of the feeds that were there do not change; the feeds that are made come after the others.

// KeyColumn is the name of the column that stands for the natural key of the row of a dataset, in a link definition's end: the row itself is what is looked up.
const KeyColumn = "$key"

// The columns the pairs of a link condition add after the columns of the From feed's dataset: the key of the row of the To side that is found, or one column for each key
// column of follow_link.
const pairColumn = "_link"

// What a pair says when the value that is looked for is no key of the To side. These are texts no row of the To side has.
const (
	PairNoMatch   = "~no-match~"
	PairAmbiguous = "~ambiguous~"
)

// How the To rows of in_range give a range.
const (
	RangeCIDR = "cidr"
	RangeSpan = "span"
)

// The value types in_range reads.
var rangeKinds = []string{"ipv4_address", "integer", "number"}

// condPlan is a link definition that was turned into pairs: the definition as it was written, for the words of its problems.
type condPlan struct {
	orig LinkDef
}

// pairSpec is what the pairs of a link condition are made of.
type pairSpec struct {
	kind string
	// in_range: the column of the From view that holds the value, how the To rows give the range, the columns of it, and the value type.
	valueCol  string
	rangeKind string
	rangeCols []string
	valueType string
	// same_parent: the parent columns of each side, and whether the two sides are the same view (a row is not paired with itself).
	parentFrom, parentTo []string
	self                 bool
	// follow_link: the columns that the link followed matches on, the columns of the From view and those of the view it reaches, the value type that tidies them, and the
	// columns of the view it reaches the pair reads.
	viaFrom, viaTo []string
	viaType        model.ValueTypeID
	take           []string
	extra          []string
}

func (s *pairSpec) name() string { return s.kind }

// compileConditions makes the feeds and link definitions that are compiled: those of the mapping, and for each link definition of a condition that is not a
// lookup of one key the derived dataset, the feed and the definition that stand for it.
func (p *Plan) compileConditions() {
	m := p.Mapping
	p.feedDefs, p.linkDefs = slices.Clone(m.Feeds), slices.Clone(m.Links)
	for i, d := range m.Links {
		switch d.Condition {
		case ConditionInRange, ConditionSameParent, ConditionFollowLink:
			p.condition(i, d)
		}
	}
}

func (p *Plan) feedByID(id string) *Feed {
	for i := range p.Mapping.Feeds {
		if p.Mapping.Feeds[i].ID == id {
			return &p.Mapping.Feeds[i]
		}
	}
	return nil
}

// condition turns one link definition into pairs.
func (p *Plan) condition(index int, d LinkDef) {
	at := ptr("links", index)
	arg := func(field, format string, args ...any) {
		where := at + ptr(field)
		if field == "from/columns" || field == "to/columns" {
			where = at + ptr(strings.TrimSuffix(field, "/columns"), "columns")
		}
		p.errs.add(ecMapLinkArg, where, Params{"link": d.ID, "condition": d.Condition, "field": field}, "link definition %s: "+format, append([]any{d.ID}, args...)...)
	}
	from, to := p.feedByID(d.From.Feed), p.feedByID(d.To.Feed)
	if from == nil || to == nil {
		return // the check of the definition tells a feed that is not there
	}
	fromCols, ok1 := p.columns[from.Dataset]
	toCols, ok2 := p.columns[to.Dataset]
	if !ok1 || !ok2 {
		return
	}
	before := p.errs.count()
	if len(d.Values) > 0 || d.Target != "" {
		arg("values", "%s does not read values or a target (only in_list does)", d.Condition)
	}
	spec := &derivedSpec{id: derivedID(d.ID), ref: d.ID, pair: &pairSpec{kind: d.Condition},
		inputs: []derivedInput{p.inputOf(from.Dataset, fromCols), p.inputOf(to.Dataset, toCols)}}
	ps := spec.pair
	rewritten := d
	rewritten.Condition, rewritten.Range, rewritten.Via = ConditionSameKey, "", ""
	var sens model.Sensitivity
	switch d.Condition {
	case ConditionInRange:
		sens = p.checkRange(d, ps, from, fromCols, toCols, arg)
		rewritten.To.Columns, rewritten.KeyType = []string{KeyColumn}, ""
	case ConditionSameParent:
		sens = p.checkParent(d, ps, from, to, fromCols, toCols, arg)
		rewritten.To.Columns, rewritten.KeyType = []string{KeyColumn}, ""
	default:
		var via *Feed
		if via, sens = p.checkFollow(index, d, ps, from, fromCols, spec, arg); via == nil {
			return
		}
	}
	for _, in := range spec.inputs {
		(opCheck{c: p.errs, ref: Refinement{ID: d.ID}, at: at}).checkInputRead(p, in)
	}
	if p.errs.count() > before {
		return
	}
	spec.out = slices.Clone(fromCols)
	for _, c := range ps.extra {
		if slices.Contains(fromCols, c) {
			arg("from/columns", "the dataset of the feed %s has a column %q, a name the pairs of a condition use", from.ID, c)
			return
		}
		spec.out = append(spec.out, c)
	}
	feed := Feed{ID: suffixed(d.ID, "-f"), Dataset: spec.id, ObjectType: from.ObjectType, Identity: from.Identity, Identifiers: from.Identifiers, Basis: from.Basis, Approximate: from.Approximate}
	if p.columns[spec.id] != nil || slices.ContainsFunc(p.feedDefs, func(f Feed) bool { return f.ID == feed.ID }) {
		arg("id", "the dataset %q or the feed %q that the condition makes has the id of another one", spec.id, feed.ID)
		return
	}
	in := p.sens[from.Dataset]
	out := colSens{}
	for k, v := range in {
		out[k] = v
	}
	for _, c := range ps.extra {
		out[c] = sens
	}
	p.addDerived(spec, out)
	p.feedDefs = append(p.feedDefs, feed)
	rewritten.From = LinkEnd{Feed: feed.ID, Columns: ps.extra}
	p.linkDefs[index] = rewritten
	if p.conds == nil {
		p.conds = map[int]*condPlan{}
	}
	p.conds[index] = &condPlan{orig: d}
}

type argFunc = func(field, format string, args ...any)

// checkRange checks in_range and reads what the pairs are made of; it gives the sensitivity of the value.
func (p *Plan) checkRange(d LinkDef, ps *pairSpec, from *Feed, fromCols, toCols []string, arg argFunc) model.Sensitivity {
	ps.extra = []string{pairColumn}
	if len(d.From.Columns) != 1 {
		arg("from/columns", "in_range reads one column of the From feed: the value that is looked for")
	}
	if !slices.Contains(rangeKinds, d.KeyType) {
		arg("key_type", "in_range needs key_type, the type of the values: %s", strings.Join(rangeKinds, ", "))
	}
	ps.valueType, ps.rangeKind, ps.rangeCols = d.KeyType, d.Range, slices.Clone(d.To.Columns)
	want := map[string]int{RangeCIDR: 1, RangeSpan: 2}[d.Range]
	switch {
	case want == 0:
		arg("range", "in_range needs range: %s (one To column with a range written 10.1.2.0/24) or %s (two To columns, the first and the last value)", RangeCIDR, RangeSpan)
	case len(d.To.Columns) != want:
		arg("to/columns", "in_range with range %s reads %d column(s) of the To feed, not %d", d.Range, want, len(d.To.Columns))
	case d.Range == RangeCIDR && d.KeyType != "ipv4_address":
		arg("key_type", "a range written as cidr is a range of addresses: key_type is ipv4_address")
	}
	for _, c := range d.From.Columns {
		if !slices.Contains(fromCols, c) {
			arg("from/columns", "column %q is not in the dataset of the From feed", c)
		}
	}
	for _, c := range d.To.Columns {
		if !slices.Contains(toCols, c) {
			arg("to/columns", "column %q is not in the dataset of the To feed", c)
		}
	}
	if len(d.From.Columns) == 1 {
		ps.valueCol = d.From.Columns[0]
		return p.sens[from.Dataset].of(ps.valueCol)
	}
	return model.SensitivityOpen
}

// checkParent checks same_parent: the same number of parent columns on each end, which are columns of the datasets of the feeds.
func (p *Plan) checkParent(d LinkDef, ps *pairSpec, from, to *Feed, fromCols, toCols []string, arg argFunc) model.Sensitivity {
	ps.extra = []string{pairColumn}
	ps.parentFrom, ps.parentTo, ps.self = slices.Clone(d.From.Columns), slices.Clone(d.To.Columns), from.Dataset == to.Dataset
	if len(d.From.Columns) == 0 || len(d.From.Columns) != len(d.To.Columns) {
		arg("from/columns", "same_parent reads the same number of columns on each end, at least one: the columns that name the parent")
	}
	for _, c := range d.From.Columns {
		if !slices.Contains(fromCols, c) {
			arg("from/columns", "column %q is not in the dataset of the From feed", c)
		}
	}
	for _, c := range d.To.Columns {
		if !slices.Contains(toCols, c) {
			arg("to/columns", "column %q is not in the dataset of the To feed", c)
		}
	}
	return p.sens[from.Dataset].highest(d.From.Columns...)
}

// checkFollow checks follow_link: the link it follows is another definition, a same_key one, that leaves the same From feed, and the columns it reads are columns of
// the feed that link arrives at. It gives that feed (nil when the condition is wrong) and the sensitivity of the columns it reads.
func (p *Plan) checkFollow(index int, d LinkDef, ps *pairSpec, from *Feed, fromCols []string, spec *derivedSpec, arg argFunc) (*Feed, model.Sensitivity) {
	viaAt := slices.IndexFunc(p.Mapping.Links, func(x LinkDef) bool { return x.ID == d.Via })
	switch {
	case d.Via == "":
		arg("via", "follow_link needs via, the id of the link definition it follows")
		return nil, ""
	case viaAt < 0 || viaAt == index:
		arg("via", "follow_link follows %q, which is no other link definition of the mapping", d.Via)
		return nil, ""
	}
	via := p.Mapping.Links[viaAt]
	switch {
	case via.Condition != ConditionSameKey:
		arg("via", "follow_link follows a same_key link, and %s has the condition %s", d.Via, via.Condition)
	case via.From.Feed != d.From.Feed:
		arg("via", "follow_link follows a link that leaves the From feed %s, and %s leaves %s", d.From.Feed, d.Via, via.From.Feed)
	}
	target := p.feedByID(via.To.Feed)
	if target == nil {
		return nil, ""
	}
	targetCols, ok := p.columns[target.Dataset]
	if !ok {
		return nil, ""
	}
	if len(d.From.Columns) == 0 || len(d.From.Columns) != len(d.To.Columns) {
		arg("from/columns", "follow_link reads the same number of columns on each end, at least one: the columns of the row the followed link arrives at, and those of the To feed")
	}
	for _, c := range d.From.Columns {
		if !slices.Contains(targetCols, c) {
			arg("from/columns", "column %q is not in the dataset of %s, the feed the followed link arrives at", c, target.ID)
		}
	}
	ps.viaFrom, ps.viaTo, ps.take = slices.Clone(via.From.Columns), slices.Clone(via.To.Columns), slices.Clone(d.From.Columns)
	for _, c := range via.From.Columns {
		if !slices.Contains(fromCols, c) {
			return nil, ""
		}
	}
	for _, c := range via.To.Columns {
		if !slices.Contains(targetCols, c) {
			return nil, ""
		}
	}
	if via.KeyType != "" {
		for _, vt := range p.reg.ValueTypes() {
			if vt.Name == via.KeyType {
				ps.viaType = vt.ID
			}
		}
	}
	for i := range d.From.Columns {
		ps.extra = append(ps.extra, pairColumn+"_"+strconv.Itoa(i+1))
	}
	spec.inputs = append(spec.inputs[:1], p.inputOf(target.Dataset, targetCols))
	return target, p.sens[target.Dataset].highest(d.From.Columns...)
}

// targetProblem is the kind and the sentence of a link that found no one object: the definition of a condition that is made of pairs tells it in its own words.
func (lp *linkPlan) targetProblem(toDS string, row Row) (kind, reason string) {
	c := lp.cond
	if c == nil {
		return ProblemLinkTarget, lp.missingTarget(toDS, row)
	}
	o := c.orig
	switch o.Condition {
	case ConditionInRange:
		value := strings.TrimPrefix(strings.TrimPrefix(row.Fields[pairColumn], PairNoMatch), PairAmbiguous)
		if strings.HasPrefix(row.Fields[pairColumn], PairAmbiguous) {
			return ProblemLinkAmbiguous, "more than one range of " + toDS + " holds the value " + strconv.Quote(value) + " of column " + o.From.Columns[0] + "; the ranges overlap"
		}
		return ProblemLinkTarget, "no range of " + toDS + " holds the value " + strconv.Quote(value) + " of column " + o.From.Columns[0] + "; a misspelt value, or the range is missing in that file"
	case ConditionFollowLink:
		vals := make([]string, len(lp.def.From.Columns))
		for i, col := range lp.def.From.Columns {
			vals[i] = strconv.Quote(strings.TrimSpace(row.Fields[col]))
		}
		return ProblemLinkTarget, "no row of " + toDS + " has the value " + strings.Join(vals, ", ") + " that the row reached by the link " + o.Via + " has in column " +
			strings.Join(o.From.Columns, ", ") + "; a misspelt value, or the row is missing in that file"
	}
	return ProblemLinkTarget, lp.missingTarget(toDS, row)
}

// The pairs: the rows a link condition's derived dataset is made of (derivedrun.go calls makePairs).

func (d *deriver) makePairs(ctx context.Context, spec *derivedSpec, emit func(derivedRow) error) error {
	switch spec.pair.kind {
	case ConditionInRange:
		return d.pairRange(ctx, spec, emit)
	case ConditionSameParent:
		return d.pairParent(spec, emit)
	}
	return d.pairFollow(spec, emit)
}

// pairParent pairs every row of the From view with every other row that has the same parent.
func (d *deriver) pairParent(spec *derivedSpec, emit func(derivedRow) error) error {
	ps := spec.pair
	fAt, tAt := placesOf(colIndex(spec.inputs[0].cols), ps.parentFrom), placesOf(colIndex(spec.inputs[1].cols), ps.parentTo)
	ls, err := d.resorted(spec, 0, keyedBy(fAt))
	if err != nil {
		return err
	}
	defer ls.remove()
	rs, err := d.resorted(spec, 1, keyedBy(tAt))
	if err != nil {
		return err
	}
	defer rs.remove()
	return d.joinRows(spec, ls, rs, func(l spoolRec, group []*joinRight) (bool, string, error) {
		made := false
		for _, g := range group {
			if ps.self && g.rec.key == l.key {
				continue
			}
			g.used, made = true, true
			if err := emit(derivedRow{key: l.key + keySep + g.rec.key, cells: append(slices.Clone(l.cells), g.rec.key)}); err != nil {
				return false, "", err
			}
		}
		return made, "", nil
	})
}

// pairFollow pairs every row of the From view with the one row of the view the followed link arrives at that has its key, and reads the columns it needs of that row.
func (d *deriver) pairFollow(spec *derivedSpec, emit func(derivedRow) error) error {
	ps := spec.pair
	via := &linkPlan{keyType: ps.viaType}
	keyed := func(at []int) func(c []string) string {
		return func(c []string) string {
			parts := make([]string, len(at))
			for i, a := range at {
				t, ok := via.tidyKey(c[a])
				if !ok {
					return ""
				}
				parts[i] = t
			}
			return "1" + strings.Join(parts, keySep)
		}
	}
	fAt, tAt := placesOf(colIndex(spec.inputs[0].cols), ps.viaFrom), placesOf(colIndex(spec.inputs[1].cols), ps.viaTo)
	takeAt := placesOf(colIndex(spec.inputs[1].cols), ps.take)
	ls, err := d.resorted(spec, 0, keyed(fAt))
	if err != nil {
		return err
	}
	defer ls.remove()
	rs, err := d.resorted(spec, 1, keyed(tAt))
	if err != nil {
		return err
	}
	defer rs.remove()
	return d.joinRows(spec, ls, rs, func(l spoolRec, group []*joinRight) (bool, string, error) {
		switch {
		case len(group) == 0:
			return false, "", nil
		case len(group) > 1:
			return false, DropAmbiguousVia, nil
		}
		g := group[0]
		cells := slices.Clone(l.cells)
		for _, a := range takeAt {
			v := strings.TrimSpace(g.rec.cells[a])
			if v == "" {
				return false, DropNoValue, nil
			}
			cells = append(cells, g.rec.cells[a])
		}
		g.used = true
		return true, "", emit(derivedRow{key: l.key + keySep + g.rec.key, cells: cells})
	})
}

// DropAmbiguousVia and DropInvalidRange are the reasons a row of a pair of a link condition did not make a row.
const (
	DropAmbiguousVia = "ambiguous_via"
	DropInvalidRange = "invalid_range"
)

// rangeKey is the text that orders the values of a type by their value, of fixed width, and false for a text that is no value of the type.
func rangeKey(kind, text string) (string, bool) {
	text = strings.TrimSpace(text)
	switch kind {
	case "ipv4_address":
		a, err := netip.ParseAddr(text)
		if err != nil || !a.Is4() {
			return "", false
		}
		b := a.As4()
		return fmt.Sprintf("%08x", binary.BigEndian.Uint32(b[:])), true
	case "integer":
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return "", false
		}
		return fmt.Sprintf("%016x", uint64(n)^(1<<63)), true
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return "", false
	}
	bits := math.Float64bits(f)
	if bits>>63 == 1 {
		bits = ^bits
	} else {
		bits |= 1 << 63
	}
	return fmt.Sprintf("%016x", bits), true
}

// rangeOf is the first and the last value of the range a row of the To view gives, as rangeKey texts, and false for a range that is none.
func (ps *pairSpec) rangeOf(cells []string, at []int) (lo, hi string, ok bool) {
	if ps.rangeKind == RangeCIDR {
		pfx, err := netip.ParsePrefix(strings.TrimSpace(cells[at[0]]))
		if err != nil || !pfx.Addr().Is4() {
			return "", "", false
		}
		b := pfx.Masked().Addr().As4()
		first := binary.BigEndian.Uint32(b[:])
		last := uint32(uint64(first) | (uint64(1)<<(32-pfx.Bits()) - 1))
		return fmt.Sprintf("%08x", first), fmt.Sprintf("%08x", last), true
	}
	lo, ok1 := rangeKey(ps.valueType, cells[at[0]])
	hi, ok2 := rangeKey(ps.valueType, cells[at[1]])
	return lo, hi, ok1 && ok2 && lo <= hi
}

// rangeActive is a range of the To view that holds the values being looked at.
type rangeActive struct {
	rec  spoolRec
	hi   string
	used bool
}

// pairRange pairs every row of the From view with the row of the To view whose range holds its value: the values and the ranges are read in order of their first
// value, and the ranges that hold the value being looked at are the only ones held in memory. A value that no range holds, and one that more than one holds, make a
// pair with the text that says it, so that the link says why it has no end.
func (d *deriver) pairRange(ctx context.Context, spec *derivedSpec, emit func(derivedRow) error) error {
	ps := spec.pair
	valueAt := colIndex(spec.inputs[0].cols)[ps.valueCol]
	rangeAt := placesOf(colIndex(spec.inputs[1].cols), ps.rangeCols)
	width := map[string]int{"ipv4_address": 8}[ps.valueType]
	if width == 0 {
		width = 16
	}
	ls, err := d.resorted(spec, 0, func(c []string) string {
		switch k, ok := rangeKey(ps.valueType, c[valueAt]); {
		case strings.TrimSpace(c[valueAt]) == "":
			return ""
		case !ok:
			return "0"
		default:
			return "1" + k
		}
	})
	if err != nil {
		return err
	}
	defer ls.remove()
	rs, err := d.resorted(spec, 1, func(c []string) string {
		lo, hi, ok := ps.rangeOf(c, rangeAt)
		if !ok {
			return "0"
		}
		return "1" + lo + hi
	})
	if err != nil {
		return err
	}
	defer rs.remove()
	ln, rn := &d.counts[spec.id].Inputs[0], &d.counts[spec.id].Inputs[1]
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
	L, R := newPeeked(lsrc), newPeeked(rsrc)
	var active []*rangeActive
	retire := func(a *rangeActive) {
		if a.used {
			rn.Through++
		} else {
			rn.drop(DropNoMatch, 1)
		}
	}
	paired := func(l spoolRec, link string) error {
		ln.Through++
		return emit(derivedRow{key: l.key, cells: append(slices.Clone(l.cells), link)})
	}
	for {
		l, ok := L.head()
		if !ok {
			break
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		L.take()
		if l.sort == "" {
			ln.drop(DropNoValue, 1)
			continue
		}
		if l.sort == "0" {
			if err := paired(l, PairNoMatch+strings.TrimSpace(l.cells[valueAt])); err != nil {
				return err
			}
			continue
		}
		v := l.sort[1:]
		for {
			r, ok := R.head()
			if !ok {
				break
			}
			if r.sort == "0" {
				rn.drop(DropInvalidRange, 1)
				R.take()
				continue
			}
			if r.sort[1:1+width] > v {
				break
			}
			R.take()
			if hi := r.sort[1+width:]; hi >= v {
				if len(active) >= d.group {
					return &incompleteMaking{reason: "more than " + strconv.Itoa(d.group) + " ranges of " + spec.inputs[1].id + " hold one value, more than a derived dataset holds at once"}
				}
				active = append(active, &rangeActive{rec: r, hi: hi})
			} else {
				rn.drop(DropNoMatch, 1)
			}
		}
		kept := active[:0]
		for _, a := range active {
			if a.hi < v {
				retire(a)
			} else {
				kept = append(kept, a)
			}
		}
		active = kept
		for _, a := range active {
			a.used = true
		}
		value := strings.TrimSpace(l.cells[valueAt])
		var err error
		switch len(active) {
		case 0:
			err = paired(l, PairNoMatch+value)
		case 1:
			err = paired(l, active[0].rec.key)
		default:
			err = paired(l, PairAmbiguous+value)
		}
		if err != nil {
			return err
		}
	}
	for _, a := range active {
		retire(a)
	}
	for {
		r, ok := R.head()
		if !ok {
			break
		}
		R.take()
		if r.sort == "0" {
			rn.drop(DropInvalidRange, 1)
		} else {
			rn.drop(DropNoMatch, 1)
		}
	}
	if L.err != nil {
		return L.err
	}
	return R.err
}
