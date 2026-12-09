package ingest

import (
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
)

func (p *Plan) compileLinks(feeds map[string]*feedPlan) {
	for i, d := range p.linkDefs {
		p.links = append(p.links, p.compileLink(d, i, feeds))
	}
}

// compileLink checks one link definition. The checks that need the link type, or a feed that was found, are made when
// that is found.
func (p *Plan) compileLink(d LinkDef, index int, feeds map[string]*feedPlan) *linkPlan {
	at := ptr("links", index)
	lp := &linkPlan{def: d, basis: model.BasisDerived, cond: p.conds[index]}
	if d.ID == "" {
		p.errs.add(ecMapLinkIDMissing, at+ptr("id"), nil, "link definition %d needs an id", index)
	}
	p.errs.checkID(ecMapLinkIDInvalid, at+ptr("id"), "link definition", d.ID, nil)
	ltOK := false
	if lt, ok := p.reg.LinkTypeByName(d.LinkType); ok {
		lp.lt, ltOK = lt, true
	} else {
		names := linkTypeNames(p.reg)
		p.errs.add(ecMapLinkType, at+ptr("link_type"), Params{"link": d.ID, "link_type": d.LinkType, "suggestions": nonNil(Similar(d.LinkType, names))},
			"link definition %s: %q is no link type of the model%s", d.ID, d.LinkType, p.didYouMean(d.LinkType, names, "praxium types list --kind link --all"))
	}
	condOK := slices.Contains(SupportedConditions, d.Condition)
	if !condOK {
		p.errs.add(ecMapLinkCond, at+ptr("condition"), Params{"link": d.ID, "condition": d.Condition, "supported": SupportedConditions},
			"link definition %s: condition %q is not in this build (%s)", d.ID, d.Condition, strings.Join(SupportedConditions, ", "))
	}
	lp.from, lp.to = feeds[d.From.Feed], feeds[d.To.Feed]
	p.checkLinkFeed(lp.from, d, "from", at+ptr("from", "feed"), d.From.Feed)
	p.checkLinkFeed(lp.to, d, "to", at+ptr("to", "feed"), d.To.Feed)
	p.checkBinding(lp, ltOK, at)
	if len(d.From.Columns) == 0 || len(d.From.Columns) != len(d.To.Columns) {
		p.errs.add(ecMapLinkCount, at+ptr("from", "columns"), Params{"link": d.ID, "from_count": len(d.From.Columns), "to_count": len(d.To.Columns)},
			"link definition %s: both ends need the same number of key columns, at least one", d.ID)
	}
	p.checkEndColumns(lp, lp.from, d, "from", at, d.From.Columns)
	p.checkEndColumns(lp, lp.to, d, "to", at, d.To.Columns)
	p.checkBasis(lp, at)
	p.linkKeyType(lp, at)
	if condOK {
		p.checkCondition(lp, at)
	}
	if ltOK {
		p.compileLinkAttrs(lp, at)
	}
	return lp
}

// checkBinding asks whether the link type allows a link between the types of the two feeds, when all three are known.
func (p *Plan) checkBinding(lp *linkPlan, ltOK bool, at string) {
	if !ltOK || lp.from == nil || lp.to == nil || !lp.from.typeOK || !lp.to.typeOK {
		return
	}
	if b, rule, ok := p.reg.BindingOrGeneral(lp.from.typ.ID, lp.to.typ.ID, lp.lt.ID); ok {
		lp.binding, lp.hasBinding, lp.general = b, true, rule
	} else {
		p.errs.add(ecMapLinkBinding, at+ptr("link_type"), Params{"link": lp.def.ID, "link_type": lp.lt.Name, "from_type": lp.from.typ.Name, "to_type": lp.to.typ.Name},
			"link definition %s: %s does not allow a link from %s to %s", lp.def.ID, lp.lt.Name, lp.from.typ.Name, lp.to.typ.Name)
	}
}

// checkLinkFeed tells an end that names a feed that does not exist.
func (p *Plan) checkLinkFeed(fp *feedPlan, d LinkDef, end, at, feed string) {
	if fp == nil {
		p.errs.add(ecMapLinkFeed, at, Params{"link": d.ID, "end": end, "feed": feed}, "link definition %s names a feed that does not exist", d.ID)
	}
}

// checkEndColumns checks the key columns of one end against the dataset of its feed, when that was found.
func (p *Plan) checkEndColumns(lp *linkPlan, fp *feedPlan, d LinkDef, end, at string, want []string) {
	if fp == nil || !fp.colsOK {
		return
	}
	for k, c := range want {
		if c == KeyColumn && lp.cond != nil {
			continue // the key of the row itself, which a link condition made of pairs looks up
		}
		if !slices.Contains(fp.cols, c) {
			p.errs.add(ecMapLinkColumn, at+ptr(end, "columns", k), Params{"link": d.ID, "end": end, "column": c, "dataset": fp.feed.Dataset},
				"link definition %s: column %q is not in the dataset", d.ID, c)
		}
	}
}

// checkBasis takes the basis the definition names, when it names one.
func (p *Plan) checkBasis(lp *linkPlan, at string) {
	if lp.def.Basis == "" {
		return
	}
	lp.basis = model.Basis(lp.def.Basis)
	if !lp.basis.Valid() {
		p.errs.add(ecMapLinkBasis, at+ptr("basis"), Params{"link": lp.def.ID, "basis": lp.def.Basis, "valid": basisNames},
			"link definition %s: basis %q is not a basis", lp.def.ID, lp.def.Basis)
	}
}

func (p *Plan) linkKeyType(lp *linkPlan, at string) {
	if lp.def.KeyType == "" {
		return
	}
	for _, vt := range p.reg.ValueTypes() {
		if vt.Name == lp.def.KeyType {
			lp.keyType = vt.ID
			return
		}
	}
	p.errs.add(ecMapLinkKeyType, at+ptr("key_type"), Params{"link": lp.def.ID, "key_type": lp.def.KeyType},
		"link definition %s: %q is no value type of the model", lp.def.ID, lp.def.KeyType)
}

// checkCondition checks what the condition of a link definition needs: slot_matches reads a container and a slot on each end; in_list
// reads the keys that are listed and the key of the To feed they lead to, one column on each end; a field a condition does not read is
// told, so that it is not taken for something that works.
func (p *Plan) checkCondition(lp *linkPlan, at string) {
	d := lp.def
	arg := func(field, format string, args ...any) {
		where := at + ptr(field)
		if field == "from/columns" || field == "to/columns" {
			where = at + ptr(strings.TrimSuffix(field, "/columns"), "columns")
		}
		p.errs.add(ecMapLinkArg, where, Params{"link": d.ID, "condition": d.Condition, "field": field}, "link definition %s: "+format, append([]any{d.ID}, args...)...)
	}
	if d.Condition != ConditionInList {
		if len(d.Values) > 0 {
			arg("values", "%s does not read values (only in_list does)", d.Condition)
		}
		if d.Target != "" {
			arg("target", "%s does not read a target (only in_list does)", d.Condition)
		}
	}
	if d.Range != "" {
		arg("range", "%s does not read a range (only in_range does)", d.Condition)
	}
	if d.Via != "" {
		arg("via", "%s does not read via (only follow_link does)", d.Condition)
	}
	switch d.Condition {
	case ConditionSlotMatches:
		checkSlotColumns(d, arg)
	case ConditionInList:
		p.checkInList(lp, arg)
	}
}

func checkSlotColumns(d LinkDef, arg func(field, format string, args ...any)) {
	for _, end := range []struct {
		name string
		cols []string
	}{{"from", d.From.Columns}, {"to", d.To.Columns}} {
		if len(end.cols) != 2 {
			arg(end.name+"/columns", "slot_matches reads two columns on each end, the container and then the slot; the %s end has %d", end.name, len(end.cols))
		}
	}
}

// checkInList checks the argument of in_list and keeps the listed keys and the target tidied by the key type in the plan.
func (p *Plan) checkInList(lp *linkPlan, arg func(field, format string, args ...any)) {
	d := lp.def
	if len(d.Values) == 0 {
		arg("values", "in_list needs the keys that are listed in values")
	}
	if d.Target == "" {
		arg("target", "in_list needs the key of the To feed the list leads to in target")
	}
	if len(d.From.Columns) != 1 || len(d.To.Columns) != 1 {
		arg("from/columns", "in_list reads one column on each end: the key that is listed and the key it leads to")
	}
	lp.listed = map[string]bool{}
	for _, v := range d.Values {
		if k, ok := lp.tidyKey(v); ok {
			lp.listed[k] = true
		} else {
			arg("values", "the listed key %q is empty or does not fit the key type", v)
		}
	}
	var ok bool
	if lp.target, ok = lp.tidyKey(d.Target); !ok && d.Target != "" {
		arg("target", "the target %q does not fit the key type", d.Target)
	}
}
