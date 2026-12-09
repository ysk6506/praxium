package ingest

import (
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

// How the To rows of in_range give a range (the pairs are made in lkpair.go).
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
	// sens is the sensitivity of the values the pairs read: the columns the pairs add have it.
	sens model.Sensitivity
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

// condEnds are the two feeds of a link definition of a condition and the columns of their datasets.
type condEnds struct {
	from, to         *Feed
	fromCols, toCols []string
}

// endsOf gives the feeds of a definition and the columns of their datasets, and false when one is not there (the check of the definition tells a feed that is
// not there).
func (p *Plan) endsOf(d LinkDef) (condEnds, bool) {
	from, to := p.feedByID(d.From.Feed), p.feedByID(d.To.Feed)
	if from == nil || to == nil {
		return condEnds{}, false
	}
	fromCols, ok1 := p.columns[from.Dataset]
	toCols, ok2 := p.columns[to.Dataset]
	return condEnds{from: from, to: to, fromCols: fromCols, toCols: toCols}, ok1 && ok2
}

type argFunc = func(field, format string, args ...any)

// condArg is the way the checks of the link definition number index tell what is wrong with it.
func (p *Plan) condArg(index int, d LinkDef) argFunc {
	at := ptr("links", index)
	return func(field, format string, args ...any) {
		where := at + ptr(field)
		if field == "from/columns" || field == "to/columns" {
			where = at + ptr(strings.TrimSuffix(field, "/columns"), "columns")
		}
		p.errs.add(ecMapLinkArg, where, Params{"link": d.ID, "condition": d.Condition, "field": field}, "link definition %s: "+format, append([]any{d.ID}, args...)...)
	}
}

// condition turns one link definition into pairs.
func (p *Plan) condition(index int, d LinkDef) {
	arg := p.condArg(index, d)
	e, ok := p.endsOf(d)
	if !ok {
		return
	}
	before := p.errs.count()
	if len(d.Values) > 0 || d.Target != "" {
		arg("values", "%s does not read values or a target (only in_list does)", d.Condition)
	}
	spec := &derivedSpec{id: derivedID(d.ID), ref: d.ID, pair: &pairSpec{kind: d.Condition},
		inputs: []derivedInput{p.inputOf(e.from.Dataset, e.fromCols), p.inputOf(e.to.Dataset, e.toCols)}}
	rewritten, sens, ok := p.shapeOf(index, d, spec, e, arg)
	spec.pair.sens = sens
	if !ok {
		return
	}
	for _, in := range spec.inputs {
		(opCheck{c: p.errs, ref: Refinement{ID: d.ID}, at: ptr("links", index)}).checkInputRead(p, in)
	}
	if p.errs.count() > before {
		return
	}
	p.addPairs(index, d, spec, e, rewritten, arg)
}

// shapeOf checks the definition of the condition and gives the same_key definition that stands for it and the sensitivity of the values the pairs read; false when
// the definition cannot be turned into pairs at all.
func (p *Plan) shapeOf(index int, d LinkDef, spec *derivedSpec, e condEnds, arg argFunc) (LinkDef, model.Sensitivity, bool) {
	ps := spec.pair
	rewritten := d
	rewritten.Condition, rewritten.Range, rewritten.Via = ConditionSameKey, "", ""
	switch d.Condition {
	case ConditionInRange:
		rewritten.To.Columns, rewritten.KeyType = []string{KeyColumn}, ""
		return rewritten, p.checkRange(d, ps, e, arg), true
	case ConditionSameParent:
		rewritten.To.Columns, rewritten.KeyType = []string{KeyColumn}, ""
		return rewritten, p.checkParent(d, ps, e, arg), true
	}
	via, sens := p.checkFollow(index, d, ps, e, spec, arg)
	return rewritten, sens, via != nil
}

// addPairs makes the derived dataset of the pairs, the feed over it and the definition that reads the feed, and puts them in the plan.
func (p *Plan) addPairs(index int, d LinkDef, spec *derivedSpec, e condEnds, rewritten LinkDef, arg argFunc) {
	ps, from := spec.pair, e.from
	spec.out = slices.Clone(e.fromCols)
	for _, c := range ps.extra {
		if slices.Contains(e.fromCols, c) {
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
	out := colSens{}
	for k, v := range p.sens[from.Dataset] {
		out[k] = v
	}
	for _, c := range ps.extra {
		out[c] = ps.sens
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

// checkColumns tells each of the columns that the dataset does not have; what names the dataset in the sentence.
func checkColumns(arg argFunc, field string, cols, have []string, what string) {
	for _, c := range cols {
		if !slices.Contains(have, c) {
			arg(field, "column %q is not in the dataset of %s", c, what)
		}
	}
}

// checkRange checks in_range and reads what the pairs are made of; it gives the sensitivity of the value.
func (p *Plan) checkRange(d LinkDef, ps *pairSpec, e condEnds, arg argFunc) model.Sensitivity {
	ps.extra = []string{pairColumn}
	if len(d.From.Columns) != 1 {
		arg("from/columns", "in_range reads one column of the From feed: the value that is looked for")
	}
	if !slices.Contains(rangeKinds, d.KeyType) {
		arg("key_type", "in_range needs key_type, the type of the values: %s", strings.Join(rangeKinds, ", "))
	}
	ps.valueType, ps.rangeKind, ps.rangeCols = d.KeyType, d.Range, slices.Clone(d.To.Columns)
	checkRangeShape(d, arg)
	checkColumns(arg, "from/columns", d.From.Columns, e.fromCols, "the From feed")
	checkColumns(arg, "to/columns", d.To.Columns, e.toCols, "the To feed")
	if len(d.From.Columns) == 1 {
		ps.valueCol = d.From.Columns[0]
		return p.sens[e.from.Dataset].of(ps.valueCol)
	}
	return model.SensitivityOpen
}

// checkRangeShape checks how the To rows give a range: cidr in one column, span in two.
func checkRangeShape(d LinkDef, arg argFunc) {
	want := map[string]int{RangeCIDR: 1, RangeSpan: 2}[d.Range]
	switch {
	case want == 0:
		arg("range", "in_range needs range: %s (one To column with a range written 10.1.2.0/24) or %s (two To columns, the first and the last value)", RangeCIDR, RangeSpan)
	case len(d.To.Columns) != want:
		arg("to/columns", "in_range with range %s reads %d column(s) of the To feed, not %d", d.Range, want, len(d.To.Columns))
	case d.Range == RangeCIDR && d.KeyType != "ipv4_address":
		arg("key_type", "a range written as cidr is a range of addresses: key_type is ipv4_address")
	}
}

// checkParent checks same_parent: the same number of parent columns on each end, which are columns of the datasets of the feeds.
func (p *Plan) checkParent(d LinkDef, ps *pairSpec, e condEnds, arg argFunc) model.Sensitivity {
	ps.extra = []string{pairColumn}
	ps.parentFrom, ps.parentTo, ps.self = slices.Clone(d.From.Columns), slices.Clone(d.To.Columns), e.from.Dataset == e.to.Dataset
	if len(d.From.Columns) == 0 || len(d.From.Columns) != len(d.To.Columns) {
		arg("from/columns", "same_parent reads the same number of columns on each end, at least one: the columns that name the parent")
	}
	checkColumns(arg, "from/columns", d.From.Columns, e.fromCols, "the From feed")
	checkColumns(arg, "to/columns", d.To.Columns, e.toCols, "the To feed")
	return p.sens[e.from.Dataset].highest(d.From.Columns...)
}

// followedLink finds the link follow_link follows: another definition of the mapping, a same_key one, that leaves the same From feed, and the feed it arrives at with the
// columns of its dataset. ok is false when the condition is wrong or what it needs is not there.
func (p *Plan) followedLink(index int, d LinkDef, arg argFunc) (via LinkDef, target *Feed, targetCols []string, ok bool) {
	viaAt := slices.IndexFunc(p.Mapping.Links, func(x LinkDef) bool { return x.ID == d.Via })
	switch {
	case d.Via == "":
		arg("via", "follow_link needs via, the id of the link definition it follows")
		return via, nil, nil, false
	case viaAt < 0 || viaAt == index:
		arg("via", "follow_link follows %q, which is no other link definition of the mapping", d.Via)
		return via, nil, nil, false
	}
	via = p.Mapping.Links[viaAt]
	switch {
	case via.Condition != ConditionSameKey:
		arg("via", "follow_link follows a same_key link, and %s has the condition %s", d.Via, via.Condition)
	case via.From.Feed != d.From.Feed:
		arg("via", "follow_link follows a link that leaves the From feed %s, and %s leaves %s", d.From.Feed, d.Via, via.From.Feed)
	}
	if target = p.feedByID(via.To.Feed); target == nil {
		return via, nil, nil, false
	}
	targetCols, ok = p.columns[target.Dataset]
	return via, target, targetCols, ok
}

// checkFollow checks follow_link and reads what the pairs are made of. It gives the feed the followed link arrives at (nil when the condition is wrong) and the
// sensitivity of the columns it reads.
func (p *Plan) checkFollow(index int, d LinkDef, ps *pairSpec, e condEnds, spec *derivedSpec, arg argFunc) (*Feed, model.Sensitivity) {
	via, target, targetCols, ok := p.followedLink(index, d, arg)
	if !ok {
		return nil, ""
	}
	if len(d.From.Columns) == 0 || len(d.From.Columns) != len(d.To.Columns) {
		arg("from/columns", "follow_link reads the same number of columns on each end, at least one: the columns of the row the followed link arrives at, and those of the To feed")
	}
	checkColumns(arg, "from/columns", d.From.Columns, targetCols, target.ID+", the feed the followed link arrives at")
	ps.viaFrom, ps.viaTo, ps.take = slices.Clone(via.From.Columns), slices.Clone(via.To.Columns), slices.Clone(d.From.Columns)
	if !containsAll(e.fromCols, via.From.Columns) || !containsAll(targetCols, via.To.Columns) {
		return nil, ""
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

// containsAll says whether every one of the wanted columns is one of the columns.
func containsAll(cols, wanted []string) bool {
	for _, c := range wanted {
		if !slices.Contains(cols, c) {
			return false
		}
	}
	return true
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
