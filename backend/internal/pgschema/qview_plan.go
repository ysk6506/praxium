package pgschema

import "strings"

// The names the evaluation of the capacity allotments reads (ADR-0243 C7): the planning types, the links between them and the
// observations they are compared with.
const (
	allotmentTypeName = "CapacityAllotment"
	orderTypeName     = "PurchaseOrder"
	limitTypeName     = "UsageLimit"
	summaryTypeName   = "UsageSummary"
	gpuTypeName       = "Accelerator"
	fulfillsLinkName  = "FULFILLS"
	enforcesLinkName  = "ENFORCES"
	appliesLinkName   = "APPLIES_TO"
	partLinkName      = "PART_OF"
)

// The words of the status of an allotment (ADR-0243 C7): nothing is ordered for it, the order has not all arrived, everything arrived but
// fewer GPUs are installed than were allotted, or the allotment is met.
const (
	AllotmentNotOrdered      = "not_ordered"
	AllotmentAwaitingReceipt = "awaiting_receipt"
	AllotmentAwaitingInstall = "awaiting_install"
	AllotmentReady           = "ready"
)

// allotmentStatus is the view that compares what was allotted with what is seen: for every allotment the quantity of the orders that fulfil
// it and how much has been received, the GPUs installed (arrived equipment that is a GPU or has GPUs as parts), the limits that enforce it
// and the GPU hours used by whoever it applies to. It is computed, never stored (ADR-0243 decision 4). The numbers of different kinds of
// objects are compared here because the comparison of ADR-0199 reads two values of one property.
//
// The view is there for every grade of a model that has the planning types, their properties and their links (ADR-0261): whether it is made
// depends on the model and never on a grade, so a caller of the lowest grade finds an empty view on a KG with nothing in it and not
// "relation does not exist". A column that is worked out from a property that the grade does not see is left out of the view of that grade, as a
// property is left out of the view of its type (ADR-0113): used_gpu_hours is worked out from a restricted property, and status from the quantities.
func (g qGen) allotmentStatus() (qObject, bool) {
	types := map[string]qType{}
	for _, t := range g.qm.Types {
		types[t.Name] = t
	}
	links := map[string]qLink{}
	for _, l := range g.qm.Links {
		links[l.Name] = l
	}
	if !g.allotmentModelHas(types, links) {
		return qObject{}, false
	}
	sg := g.allotmentSightOf(types)
	sel, columns := sg.columns()
	body := "SELECT " + strings.Join(sel, ", ") + " FROM (" + g.typeView(types[allotmentTypeName]).Body + ") al " + strings.Join(g.allotmentJoins(types, links, sg), " ")
	return qObject{What: WhatView, Name: ViewAllotment, Barrier: g.scoped, Body: body,
		Comment: "Every capacity allotment against what is seen: the quantity ordered and received for it, the GPUs installed, the limit that enforces it and the GPU hours used by whoever it applies to. status says where it stands: not_ordered, awaiting_receipt, awaiting_install or ready. A column that is worked out from a property the grade does not see is not in the view of that grade.",
		Columns: columns}, true
}

// allotmentModelHas says whether the model has what the view is made from: the planning types with their properties and the links between them. It does not
// ask what a grade sees, so that the view is made for every grade or for none (ADR-0261).
func (g qGen) allotmentModelHas(types map[string]qType, links map[string]qLink) bool {
	need := map[string][]string{allotmentTypeName: {"quantity", "resource_kind"}, orderTypeName: {"quantity_ordered", "quantity_received"},
		limitTypeName: {"amount", "resource_kind"}, summaryTypeName: {"amount_used", "resource_kind"}, gpuTypeName: nil}
	for name, attrs := range need {
		t, ok := types[name]
		if !ok {
			return false
		}
		for _, a := range attrs {
			if !hasAttr(t.Docs, a) && !hasAttr(t.Own, a) && !hasAttr(g.qm.Common, a) {
				return false
			}
		}
	}
	for _, name := range []string{fulfillsLinkName, enforcesLinkName, appliesLinkName, partLinkName} {
		if _, ok := links[name]; !ok {
			return false
		}
	}
	return true
}

// allotmentSight is which columns of the view a grade can work out: a column is in the view of a grade only when the grade sees every property it reads.
type allotmentSight struct {
	kind, quantity, ordered, received, limit, used, status bool
}

// allotmentSightOf reads what the grade sees of the properties the columns are worked out from.
func (g qGen) allotmentSightOf(types map[string]qType) allotmentSight {
	see := func(typeName string, attrs ...string) bool {
		t := types[typeName]
		for _, a := range attrs {
			if !hasAttr(g.columns(t.Docs), a) && !hasAttr(g.columns(t.Own), a) && !hasAttr(g.columns(g.qm.Common), a) {
				return false
			}
		}
		return true
	}
	sg := allotmentSight{kind: see(allotmentTypeName, "resource_kind"), quantity: see(allotmentTypeName, "quantity"),
		ordered: see(orderTypeName, "quantity_ordered"), received: see(orderTypeName, "quantity_received"), used: see(summaryTypeName, "amount_used", "resource_kind")}
	sg.limit = sg.kind && see(limitTypeName, "amount", "resource_kind")
	sg.status = sg.kind && sg.quantity && sg.ordered && sg.received
	return sg
}

// columns are the select list and the descriptions of the columns the grade has, in the order the view has them for the highest grade.
func (sg allotmentSight) columns() ([]string, []qComment) {
	status := "CASE WHEN COALESCE(po.ordered, 0) = 0 THEN '" + AllotmentNotOrdered + "' WHEN COALESCE(po.received, 0) < po.ordered THEN '" + AllotmentAwaitingReceipt +
		"' WHEN al.resource_kind = 'gpu' AND gp.installed < al.quantity THEN '" + AllotmentAwaitingInstall + "' ELSE '" + AllotmentReady + "' END"
	sel := []string{"al.id AS id", "al.name AS name"}
	columns := []qComment{{colID, "The number of the allotment."}, {colName, "The name of the allotment."}}
	for _, c := range []struct {
		ok               bool
		expr, name, text string
	}{
		{sg.kind, "al.resource_kind", "resource_kind", "What was allotted."},
		{sg.quantity, "al.quantity", "allotted", "The quantity allotted."},
		{sg.ordered, "COALESCE(po.ordered, 0)", "ordered", "The quantity of the orders that fulfil the allotment."},
		{sg.received, "COALESCE(po.received, 0)", "received", "The quantity of those orders that has arrived."},
		{true, "gp.installed", "installed_gpus", "The GPUs that arrived for the allotment: arrived equipment that is a GPU, or has GPUs as parts."},
		{sg.limit, "COALESCE(lim.total, 0)", "limit_total", "The sum of the limits of the same kind that enforce the allotment."},
		{sg.used, "COALESCE(us.hours, 0)", "used_gpu_hours", "The GPU hours of the usage summaries of whatever the allotment applies to."},
		{sg.status, status, "status", "not_ordered, awaiting_receipt, awaiting_install or ready."},
	} {
		if c.ok {
			sel = append(sel, c.expr+" AS "+c.name)
			columns = append(columns, qComment{c.name, c.text})
		}
	}
	return sel, columns
}

// allotmentJoins are the lateral joins the columns of the grade read: the orders, the GPUs installed, the limits and the hours used.
func (g qGen) allotmentJoins(types map[string]qType, links map[string]qLink, sg allotmentSight) []string {
	v := func(t qType) string { return "(" + g.typeView(t).Body + ")" }
	l := func(name string) string { return "(" + g.linkView(links[name]).Body + ")" }
	var from []string
	if sg.ordered || sg.received {
		var sums []string
		if sg.ordered {
			sums = append(sums, "sum(p.quantity_ordered) AS ordered")
		}
		if sg.received {
			sums = append(sums, "sum(p.quantity_received) AS received")
		}
		from = append(from, "CROSS JOIN LATERAL (SELECT "+strings.Join(sums, ", ")+" FROM "+l(fulfillsLinkName)+" l JOIN "+v(types[orderTypeName])+
			" p ON p.id = l.src WHERE l.dst = al.id) po")
	}
	arrived := "SELECT l1.src AS id FROM " + l(fulfillsLinkName) + " l1 JOIN " + l(fulfillsLinkName) + " l2 ON l2.src = l1.dst WHERE l2.dst = al.id"
	from = append(from, "CROSS JOIN LATERAL (SELECT count(*) AS installed FROM "+v(types[gpuTypeName])+" a WHERE a.id IN ("+arrived+
		" UNION SELECT pt.src FROM "+l(partLinkName)+" pt WHERE pt.dst IN ("+arrived+"))) gp")
	if sg.limit {
		from = append(from, "CROSS JOIN LATERAL (SELECT sum(u.amount) AS total FROM "+l(enforcesLinkName)+" l JOIN "+v(types[limitTypeName])+
			" u ON u.id = l.src WHERE l.dst = al.id AND u.resource_kind = al.resource_kind) lim")
	}
	if sg.used {
		from = append(from, "CROSS JOIN LATERAL (SELECT sum(s.amount_used) AS hours FROM "+l(appliesLinkName)+" la JOIN "+l(appliesLinkName)+" ls ON ls.dst = la.dst JOIN "+
			v(types[summaryTypeName])+" s ON s.id = ls.src WHERE la.src = al.id AND s.resource_kind = 'gpu_hour') us")
	}
	return from
}
