package pgschema

import (
	"strconv"
	"strings"
)

// The names the evaluation of the redundancy groups reads (ADR-0199 decision 5): the root type of the groups, the link type that makes an
// object a member of a group, the volatile property that every type has for its state, and the property of a group that gives its threshold.
const (
	groupTypeName  = "RedundancyGroup"
	memberLinkName = "MEMBER_OF"
	stateAttrName  = "oper_state"
	minAliveName   = "min_alive"
)

// The words of the evaluation. A group is ok when enough members are alive, failed when too few can be alive even if every member whose
// state is not known is, and unknown otherwise (kg-model.md 7.2).
const (
	GroupOK      = "ok"
	GroupFailed  = "failed"
	GroupUnknown = "unknown"
	// The sources of the threshold: written by the source, the default of the kind of group (an assumption), or none.
	MinAliveStated  = "stated"
	MinAliveDefault = "default"
	MinAliveNone    = "none"
)

// redundancyStatus is the view that evaluates every redundancy group: how many of its members are alive, down and unknown, the threshold
// min_alive with where it came from and how far it can be trusted, the spare (alive members above the threshold), and the status as
// ok, failed or unknown (REQ-102). A threshold the source did not give is the default of the kind of group and is said to be an assumption
// (REQ-432); status_facts_only does not use it. A group with no threshold at all is judged only where every possible threshold gives the
// same answer (kg-model.md 7.3). The members are those the KG knows: the view does not say the list is whole. It is made only for a model
// that has the groups, the membership link and the state of an object.
func (g qGen) redundancyStatus() (qObject, bool) {
	var group qType
	for _, t := range g.qm.Types {
		if t.Name == groupTypeName {
			group = t
		}
	}
	var member qLink
	for _, l := range g.qm.Links {
		if l.Name == memberLinkName {
			member = l
		}
	}
	if group.No == 0 || member.No == 0 || !hasAttr(g.columns(group.Docs), minAliveName) || !hasAttr(g.columns(g.qm.Common), stateAttrName) {
		return qObject{}, false
	}
	state := QuoteIdent(stateAttrName)
	min := QuoteIdent(minAliveName)
	assumed := g.assumedMinAlive()
	counts := "SELECT count(*) AS members, count(*) FILTER (WHERE o." + state + " IN ('up', 'degraded')) AS alive, " +
		"count(*) FILTER (WHERE o." + state + " = 'down') AS down, " +
		"count(*) FILTER (WHERE o." + state + " IS NULL OR o." + state + " NOT IN ('up', 'degraded', 'down')) AS unknown FROM (" + g.linkView(member).Body + ") l JOIN (" +
		g.objectView().Body + ") o ON o.id = l.src WHERE l.dst = gr.id"
	threshold := "SELECT CASE WHEN gr." + min + " IS NOT NULL THEN gr." + min + "::integer ELSE " + assumed + " END AS k, " +
		"CASE WHEN gr." + min + " IS NOT NULL THEN COALESCE(gr.provenance->" + QuoteLiteral(minAliveName) + "->>'g', 'fact') WHEN " + assumed + " IS NOT NULL THEN 'assumed' ELSE 'unknown' END AS grade, " +
		"CASE WHEN gr." + min + " IS NOT NULL THEN '" + MinAliveStated + "' WHEN " + assumed + " IS NOT NULL THEN '" + MinAliveDefault + "' ELSE '" + MinAliveNone + "' END AS source"
	body := "SELECT gr.id AS id, gr.name AS name, ot.type AS type, c.members AS members, c.alive AS alive, c.down AS down, c.unknown AS unknown, " +
		"x.k AS min_alive, x.source AS min_alive_source, x.grade AS min_alive_grade, " +
		"CASE WHEN x.k IS NULL THEN NULL ELSE c.alive - x.k END AS spare, " +
		statusSQL("x.k") + " AS status, " +
		statusSQL("CASE WHEN x.grade = 'fact' THEN x.k END") + " AS status_facts_only " +
		"FROM (" + g.typeView(group).Body + ") gr JOIN (" + g.objectView().Body + ") ot ON ot.id = gr.id " +
		"CROSS JOIN LATERAL (" + counts + ") c CROSS JOIN LATERAL (" + threshold + ") x"
	return qObject{What: WhatView, Name: ViewRedundancy, Barrier: g.scoped, Body: body,
		Comment: "Every redundancy group, judged by the state of its members: ok when enough are alive, failed when too few can be, unknown otherwise. A group the source gave no min_alive uses the default of its kind and says so in min_alive_source. A group with a spare of 0 has no member to lose.",
		Columns: []qComment{{colID, "The number of the group."}, {colName, "The name of the group."}, {"type", "The type of the group."},
			{"members", "How many members the KG knows of. A member the KG does not know of is not counted."},
			{"alive", "How many members are up or degraded."}, {"down", "How many members are down."},
			{"unknown", "How many members have no known state."},
			{"min_alive", "The fewest members that must be alive; empty when neither the source nor the kind of group gives it."},
			{"min_alive_source", "stated (the source gave it), default (the default of the kind of group) or none."},
			{"min_alive_grade", "The evidence grade of min_alive: fact, assumed or unknown. The default of a kind of group is assumed."},
			{"spare", "alive minus min_alive: how many members the group can lose. Empty when min_alive is not known."},
			{"status", "ok, failed or unknown, with the default min_alive used where there is one."},
			{"status_facts_only", "The same without a min_alive that is assumed: it counts only a threshold that is a fact."}}}, true
}

// statusSQL is the status of a group from its counts (the columns of c) and the expression of the threshold: with a threshold, ok when
// the members alive reach it and failed when they could not reach it if every member of unknown state were alive; without one, ok only
// when every member is alive and failed only when none can be.
func statusSQL(k string) string {
	return "CASE WHEN c.members = 0 THEN '" + GroupUnknown + "' WHEN (" + k + ") IS NULL THEN CASE WHEN c.alive = c.members THEN '" + GroupOK +
		"' WHEN c.alive + c.unknown = 0 THEN '" + GroupFailed + "' ELSE '" + GroupUnknown + "' END " +
		"WHEN c.alive >= (" + k + ") THEN '" + GroupOK + "' WHEN c.alive + c.unknown < (" + k + ") THEN '" + GroupFailed + "' ELSE '" + GroupUnknown + "' END"
}

// assumedMinAlive is the expression of the default min_alive by the type of the group, from the table of the registry: a number, or the
// majority of the members for a quorum group. It is null for a kind of group with no default.
func (g qGen) assumedMinAlive() string {
	var whens []string
	for _, t := range g.qm.Types {
		rule, ok := g.qm.Assumed[t.No]
		if !ok {
			continue
		}
		then := strconv.Itoa(rule.Fixed)
		if rule.Majority {
			then = "CASE WHEN c.members >= 1 THEN c.members / 2 + 1 END"
		}
		whens = append(whens, "WHEN "+QuoteLiteral(t.View)+" THEN "+then)
	}
	if len(whens) == 0 {
		return "NULL::integer"
	}
	return "(CASE ot.type " + strings.Join(whens, " ") + " END)"
}

func hasAttr(attrs []qAttr, name string) bool {
	for _, a := range attrs {
		if a.Name == name {
			return true
		}
	}
	return false
}

// identityEventView is the merges, splits and revivals of the identity of objects, in the order they were made (REQ-104). An event says
// that the object retired was taken into the survivor (merge), that the retired one was split off it (split), or that a closed object
// came back (revive), and which links changed their ids with it. The history is never rewound. It is made for every model: the table is
// part of the storage of every KG.
func (g qGen) identityEventView() (qObject, bool) {
	body := "SELECT e.change_seq AS change_seq, e.ord AS ord, b.applied_at AS applied_at, e.event_kind AS kind, e.retired_obj_no AS retired, " +
		"e.into_obj_no AS survivor, e.link_ref_map AS link_map FROM " + g.tbl(TableIdentityEvent) + " e JOIN " + g.tbl(TableChangeBatch) + " b ON b.change_seq = e.change_seq"
	var conds []string
	if g.watermark {
		conds = append(conds, "e.change_seq <= "+g.readWatermark())
	}
	if g.scoped {
		// an event joins two objects, so it is a row only when the row scope covers both; the references of the links that changed with it name objects too
		conds = append(conds, g.visibleObjNo("e.retired_obj_no"), g.visibleObjNo("e.into_obj_no"))
		body = strings.Replace(body, "e.link_ref_map AS link_map", "NULL::jsonb AS link_map", 1)
	}
	if len(conds) > 0 {
		body += " WHERE " + strings.Join(conds, " AND ")
	}
	return qObject{What: WhatView, Name: ViewIdentityEvent, Barrier: g.scoped, Body: body,
		Comment: "The merges, splits and revivals of the identity of objects, in order. An object that was merged is retired and its number is never given again; the survivor holds the identity.",
		Columns: []qComment{{"change_seq", "The change number the event was made in."}, {"ord", "The place of the event among those of the change."},
			{"applied_at", "The time the change was applied."}, {"kind", "merge, split or revive."},
			{"retired", "The number of the object that was taken into the survivor (a merge), split off it (a split) or brought back (a revival)."},
			{"survivor", "The number of the object that holds the identity."},
			{"link_map", "The links whose ids changed with the event, as a jsonb array of old and new references."}}}, true
}
