package httpapi

import (
	"errors"
	"slices"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/lineage"
)

// The routes of the lineage of the definitions (definitions-lineage.md, REQ-172, REQ-186, REQ-122): the graph from the columns of the
// sources to the attributes and link types, what a change of a definition reaches, and which rule gives a value of the KG. They read the
// head of the definitions and the role that reads is enough. They are on the servers that have the definition items.

func lineageRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/definitions-lineage", reader, (*call).lineageGraph),
		get("/v1/definitions-lineage/trace", reader, (*call).lineageTrace),
		post("/v1/definitions-lineage/what-depends", reader, (*call).lineageWhatDepends),
	}
}

// lineageParams reads the query of a lineage GET: only the names it lists are taken, each once.
func (c *call) lineageParams(names ...string) (map[string]string, bool) {
	out := map[string]string{}
	for key, values := range c.r.URL.Query() {
		if !slices.Contains(names, key) {
			c.fail("invalid_input.param_unknown", map[string]any{"param": key})
			return nil, false
		}
		out[key] = values[len(values)-1]
	}
	return out, true
}

// lineageGraphQuery reads and checks the query of GET /v1/definitions-lineage.
func (c *call) lineageGraphQuery() (start lineage.Start, dir string, ok bool) {
	q, ok := c.lineageParams("item_id", "node", "direction")
	if !ok {
		return start, "", false
	}
	dir = q["direction"]
	if dir == "" {
		dir = lineage.Both
	}
	bad := ""
	switch {
	case dir != lineage.Up && dir != lineage.Down && dir != lineage.Both:
		bad = "direction"
	case q["item_id"] != "" && q["node"] != "":
		bad = "node"
	}
	if bad != "" {
		c.fail("invalid_input.param_invalid", map[string]any{"param": bad})
		return start, "", false
	}
	return lineage.Start{ItemID: q["item_id"], NodeID: q["node"]}, dir, true
}

// lineageGraph serves GET /v1/definitions-lineage: the whole graph, or what an item or a node reaches, with the flow (down), against it
// (up) or both.
func (c *call) lineageGraph() {
	svc, ok := c.itemsService()
	if !ok {
		return
	}
	start, dir, ok := c.lineageGraphQuery()
	if !ok {
		return
	}
	g, err := svc.Lineage(c.r.Context())
	if err != nil {
		c.itemsError(err)
		return
	}
	nodes, edges, err := g.Walk(start, dir)
	if err != nil {
		if start.NodeID != "" {
			c.notFound("lineage-node", start.NodeID)
		} else {
			c.notFound("definition-item", start.ItemID)
		}
		return
	}
	nodes, edges = c.lineageSeen(nodes, edges)
	c.ok(map[string]any{"nodes": nodes, "edges": edges}, map[string]any{"definition_set": setView(DefinitionSetRef{No: g.SetNo, Hash: g.SetHash})})
}

// lineageSeen is the nodes and the edges of the lineage the caller may read: what is made of a source it does not read is not in the graph (REQ-1232), the
// nodes of that source and the edges that touch them. The lists are never nil.
func (c *call) lineageSeen(nodes []lineage.Node, edges []lineage.Edge) ([]lineage.Node, []lineage.Edge) {
	sees := c.newSight()
	kept := map[string]bool{}
	shown := make([]lineage.Node, 0, len(nodes))
	for _, n := range nodes {
		if n.Source == "" || sees.source(n.Source) {
			kept[n.ID] = true
			shown = append(shown, n)
		}
	}
	seen := make([]lineage.Edge, 0, len(edges))
	for _, e := range edges {
		if kept[e.From] && kept[e.To] {
			seen = append(seen, e)
		}
	}
	return shown, seen
}

// dependsSeen is what a change reaches that the caller may read: a source it does not read is left out.
func (c *call) dependsSeen(list []lineage.Dependent) []lineage.Dependent {
	sees := c.newSight()
	out := list[:0:0]
	for _, d := range list {
		if d.Kind != "source" || sees.source(d.Name) {
			out = append(out, d)
		}
	}
	return out
}

// whatDependsBody is the body of what-depends.
type whatDependsBody struct {
	Target struct {
		Kind       string `json:"kind"`
		ItemID     string `json:"item_id"`
		Source     string `json:"source"`
		Dataset    string `json:"dataset"`
		Column     string `json:"column"`
		Feed       string `json:"feed"`
		ObjectType string `json:"object_type"`
		Attribute  string `json:"attribute"`
		LinkType   string `json:"link_type"`
	} `json:"target"`
	Action string `json:"action"`
	// UsageDays is how many days back the callers that read what the change reaches are looked for (30 when empty).
	UsageDays int `json:"usage_days"`
}

// lineageWhatDepends serves POST /v1/definitions-lineage/what-depends: the definitions, object types, attributes and link types a change
// of the target reaches, each with whether it breaks or may change.
func (c *call) lineageWhatDepends() {
	svc, ok := c.itemsService()
	if !ok {
		return
	}
	var body whatDependsBody
	if !c.readBody(&body) {
		return
	}
	t := body.Target
	target := lineage.Target{Kind: t.Kind, ItemID: t.ItemID, Source: t.Source, Dataset: t.Dataset, Column: t.Column, Feed: t.Feed, ObjectType: t.ObjectType,
		Attribute: t.Attribute, LinkType: t.LinkType}
	if body.Action == "" {
		body.Action = lineage.ActionModify
	}
	g, err := svc.Lineage(c.r.Context())
	if err != nil {
		c.itemsError(err)
		return
	}
	if body.UsageDays < 0 || body.UsageDays > 3650 {
		c.fail("invalid_input.field", nil, field("/usage_days", "invalid_input.field_format", map[string]any{"expected": "a number of days from 1 to 3650"}))
		return
	}
	if t.Source != "" && !c.newSight().source(t.Source) {
		c.notFound("lineage-target", "")
		return
	}
	impact, err := g.WhatDepends(target, body.Action)
	if err != nil {
		c.lineageTargetError(err, t.Kind)
		return
	}
	impact.Depends = c.dependsSeen(impact.Depends)
	readers, included, failed := c.readersOf(impact, body.UsageDays)
	if failed {
		return
	}
	// The callers and the saved queries a change reaches come from the history of the reads, which the admin and the auditor may read (ADR-0201).
	c.ok(impactWithReaders{Impact: impact, Readers: readers},
		map[string]any{"definition_set": setView(DefinitionSetRef{No: g.SetNo, Hash: g.SetHash}), "readers_included": included})
}

// lineageTargetError says what is wrong in a target: a field that is missing or of no kind is a wrong request, and a thing the
// definitions do not have is not found.
func (c *call) lineageTargetError(err error, kind string) {
	var et *lineage.ErrTarget
	if !errors.As(err, &et) {
		c.itemsError(err)
		return
	}
	pointer := "/target/" + et.Field
	if et.Field == "action" {
		pointer = "/action"
	}
	switch {
	case et.Reason == "required":
		c.fail("invalid_input.field", nil, field(pointer, "invalid_input.field_required", map[string]any{}))
	case et.Field == "kind" || et.Field == "action":
		c.fail("invalid_input.field", nil, field(pointer, "invalid_input.field_format", map[string]any{"expected": lineageChoices(et.Field)}))
	default:
		c.notFound("lineage-target", "")
	}
}

func lineageChoices(field string) string {
	if field == "action" {
		return lineage.ActionModify + ", " + lineage.ActionRetire + " or " + lineage.ActionDelete
	}
	return "item, source, dataset, column, feed, object_type, attribute or link_type"
}

// traceQuery reads and checks the query of GET /v1/definitions-lineage/trace; kg is the KG to compare with, or "".
func (c *call) traceQuery() (in lineage.TraceQuery, kg string, ok bool) {
	q, ok := c.lineageParams("source_ref", "object_type", "attribute", "link_type", "kg")
	if !ok {
		return in, "", false
	}
	in = lineage.TraceQuery{SourceRef: q["source_ref"], ObjectType: q["object_type"], Attribute: q["attribute"], LinkType: q["link_type"]}
	bad := ""
	switch {
	case in.SourceRef == "":
		bad = "source_ref"
	case in.LinkType != "" && in.ObjectType != "", in.LinkType == "" && in.ObjectType == "":
		bad = "object_type"
	case in.LinkType == "" && in.Attribute == "":
		bad = "attribute"
	}
	if bad != "" {
		c.fail("invalid_input.param_invalid", map[string]any{"param": bad})
		return in, "", false
	}
	return in, q["kg"], true
}

// lineageTrace serves GET /v1/definitions-lineage/trace: which rules of the definitions give a value of the KG (REQ-122). The reference
// is the source_ref the value keeps (get gives it for an attribute, and for the object as a whole in provenance_refs); the value is
// named by object_type and attribute, or by link_type (and attribute, for an attribute of the link). With kg, the answer says whether the
// KG was built with the definitions the rules are read from.
func (c *call) lineageTrace() {
	svc, ok := c.itemsService()
	if !ok {
		return
	}
	in, kgName, ok := c.traceQuery()
	if !ok {
		return
	}
	g, err := svc.Lineage(c.r.Context())
	if err != nil {
		c.itemsError(err)
		return
	}
	if rec, perr := lineage.ParseRef(in.SourceRef); perr == nil && !c.newSight().source(rec.SourceID) {
		c.notFound("source", rec.SourceID)
		return
	}
	res, err := g.Trace(in)
	if err != nil {
		c.fail("invalid_input.param_invalid", map[string]any{"param": "source_ref"})
		return
	}
	data := map[string]any{"record": res.Record, "source": res.Source, "rules": res.Rules, "definition_set": setView(DefinitionSetRef{No: g.SetNo, Hash: g.SetHash})}
	if kgName != "" {
		kg, ok := c.traceKG(kgName, g.SetHash)
		if !ok {
			return
		}
		data["kg"] = kg
	}
	c.ok(data, nil)
}

// traceKG says whether a KG was built with the definition set the rules are read from.
func (c *call) traceKG(name, setHash string) (map[string]any, bool) {
	if !c.graphReady() {
		return nil, false
	}
	kg, err := c.s.kgs.GetKG(c.r.Context(), name)
	if err != nil {
		c.failErr(err)
		return nil, false
	}
	return map[string]any{"id": kg.ID.String(), "alias": aliasValue(kg), "definition_set": kg.DefinitionSetHash.String(), "built_with_these_definitions": kg.DefinitionSetHash.String() == setHash}, true
}

// aliasValue is the alias a KG answers to as an answer says it: "main" for the production KG, null for any other.
func aliasValue(kg graph.KG) any {
	if kg.Role == graph.RoleProduction {
		return graph.MainAlias
	}
	return nil
}
