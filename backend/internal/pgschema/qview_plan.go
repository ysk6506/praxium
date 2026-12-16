package pgschema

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
// objects are compared here because the comparison of ADR-0199 reads two values of one property. It is made only for a model that has the
// planning types and their links.
func (g qGen) allotmentStatus() (qObject, bool) {
	types := map[string]qType{}
	for _, t := range g.qm.Types {
		types[t.Name] = t
	}
	links := map[string]qLink{}
	for _, l := range g.qm.Links {
		links[l.Name] = l
	}
	need := map[string][]string{allotmentTypeName: {"quantity", "resource_kind"}, orderTypeName: {"quantity_ordered", "quantity_received"},
		limitTypeName: {"amount", "resource_kind"}, summaryTypeName: {"amount_used", "resource_kind"}, gpuTypeName: nil}
	for name, attrs := range need {
		t, ok := types[name]
		if !ok {
			return qObject{}, false
		}
		for _, a := range attrs {
			if !hasAttr(g.columns(t.Docs), a) && !hasAttr(g.columns(t.Own), a) && !hasAttr(g.columns(g.qm.Common), a) {
				return qObject{}, false
			}
		}
	}
	for _, name := range []string{fulfillsLinkName, enforcesLinkName, appliesLinkName, partLinkName} {
		if _, ok := links[name]; !ok {
			return qObject{}, false
		}
	}
	v := func(t qType) string { return "(" + g.typeView(t).Body + ")" }
	l := func(name string) string { return "(" + g.linkView(links[name]).Body + ")" }
	orders := "SELECT sum(p.quantity_ordered) AS ordered, sum(p.quantity_received) AS received FROM " + l(fulfillsLinkName) + " l JOIN " + v(types[orderTypeName]) +
		" p ON p.id = l.src WHERE l.dst = al.id"
	arrived := "SELECT l1.src AS id FROM " + l(fulfillsLinkName) + " l1 JOIN " + l(fulfillsLinkName) + " l2 ON l2.src = l1.dst WHERE l2.dst = al.id"
	installed := "SELECT count(*) AS installed FROM " + v(types[gpuTypeName]) + " a WHERE a.id IN (" + arrived +
		" UNION SELECT pt.src FROM " + l(partLinkName) + " pt WHERE pt.dst IN (" + arrived + "))"
	limits := "SELECT sum(u.amount) AS total FROM " + l(enforcesLinkName) + " l JOIN " + v(types[limitTypeName]) + " u ON u.id = l.src WHERE l.dst = al.id AND u.resource_kind = al.resource_kind"
	used := "SELECT sum(s.amount_used) AS hours FROM " + l(appliesLinkName) + " la JOIN " + l(appliesLinkName) + " ls ON ls.dst = la.dst JOIN " + v(types[summaryTypeName]) +
		" s ON s.id = ls.src WHERE la.src = al.id AND s.resource_kind = 'gpu_hour'"
	status := "CASE WHEN COALESCE(po.ordered, 0) = 0 THEN '" + AllotmentNotOrdered + "' WHEN COALESCE(po.received, 0) < po.ordered THEN '" + AllotmentAwaitingReceipt +
		"' WHEN al.resource_kind = 'gpu' AND gp.installed < al.quantity THEN '" + AllotmentAwaitingInstall + "' ELSE '" + AllotmentReady + "' END"
	body := "SELECT al.id AS id, al.name AS name, al.resource_kind AS resource_kind, al.quantity AS allotted, COALESCE(po.ordered, 0) AS ordered, " +
		"COALESCE(po.received, 0) AS received, gp.installed AS installed_gpus, COALESCE(lim.total, 0) AS limit_total, COALESCE(us.hours, 0) AS used_gpu_hours, " +
		status + " AS status FROM " + v(types[allotmentTypeName]) + " al CROSS JOIN LATERAL (" + orders + ") po CROSS JOIN LATERAL (" + installed + ") gp " +
		"CROSS JOIN LATERAL (" + limits + ") lim CROSS JOIN LATERAL (" + used + ") us"
	return qObject{What: WhatView, Name: ViewAllotment, Barrier: g.scoped, Body: body,
		Comment: "Every capacity allotment against what is seen: the quantity ordered and received for it, the GPUs installed, the limit that enforces it and the GPU hours used by whoever it applies to. status says where it stands: not_ordered, awaiting_receipt, awaiting_install or ready.",
		Columns: []qComment{{colID, "The number of the allotment."}, {colName, "The name of the allotment."}, {"resource_kind", "What was allotted."},
			{"allotted", "The quantity allotted."}, {"ordered", "The quantity of the orders that fulfil the allotment."}, {"received", "The quantity of those orders that has arrived."},
			{"installed_gpus", "The GPUs that arrived for the allotment: arrived equipment that is a GPU, or has GPUs as parts."},
			{"limit_total", "The sum of the limits of the same kind that enforce the allotment."},
			{"used_gpu_hours", "The GPU hours of the usage summaries of whatever the allotment applies to."},
			{"status", "not_ordered, awaiting_receipt, awaiting_install or ready."}}}, true
}
