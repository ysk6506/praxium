package httpapi

import (
	"encoding/json"
	"github.com/ysk6506/praxium/backend/internal/access"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// The graph store of each KG (ADR-0173): where a KG is copied is told with the KG, chosen by PATCH /v1/kgs/{kg}, and the copy is made again by
// POST /v1/kgs/{kg}/graph-store:rebuild.

// kgIfMatch judges If-Match of a change of the graph store of a KG against the answer GET /v1/kgs/{kg} gives now. A KG that is not made yet
// (main, which the change makes) has none: only "*" holds.
func (c *call) kgIfMatch(ref string) bool {
	kg, err := c.s.kgs.GetKG(c.r.Context(), ref)
	switch {
	case kernel.CodeOf(err) == graph.CodeKGNotFound:
		return c.ifMatch("")
	case err != nil:
		c.failErr(err)
		return false
	}
	view, ok := c.kgAnswer(kg)
	if !ok {
		return false
	}
	raw, _ := json.Marshal(map[string]any{"data": view, "meta": map[string]any{"allowed_actions": c.allowedActions("kg", kg.ID.String())}})
	return c.ifMatch(digestETag(raw))
}

// graphViews adds where a KG is copied to the view of the KG: null and null for a server that copies nowhere.
func (c *call) graphViews(kg graph.KG, view map[string]any, whole bool) {
	view["graph_store"], view["graph_export"] = nil, nil
	if c.s.graphs == nil {
		return
	}
	g, err := c.s.graphs.KGGraph(c.r.Context(), kg)
	if err != nil {
		c.s.log.Warn("praxium could not tell where a KG is copied", "kg", kg.ID.String(), "error", err.Error(), "trace_id", c.trace)
		return
	}
	if g.Bound {
		view["graph_store"] = map[string]any{"id": g.Store, "graph": g.Graph}
	}
	if e := g.Export; e != nil {
		out := map[string]any{"via": e.Via, "graph": e.Graph, "loaded": e.Loaded, "ok": nil, "code": textOrNil(e.Code), "whole": e.Whole,
			"generation": e.Generation, "at": nil, "running": e.Running, "stale": e.Stale}
		if whole { // what the last copy wrote counts the objects of the whole KG, hidden ones too (ADR-0217)
			out["nodes"], out["relationships"], out["removed"], out["change_seq"] = e.Nodes, e.Relationships, e.Removed, e.Seq
		}
		if e.Tried {
			out["ok"], out["at"] = e.OK, e.At.UTC().Format(time.RFC3339)
		}
		out["cause"] = nil
		if !e.OK && e.Cause != "" {
			// what FalkorDB answered may hold words of the KG: the caller who may inspect the sources reads it (ADR-0238)
			text, hidden := e.Cause, false
			if !c.s.authz.Decide(c.subject, access.AbilityInspectSources, access.Target{Kind: "source"}).Allowed {
				text, hidden = "", true
			}
			out["cause"] = ingestsvc.NewOutcomeCause(e.Code, text, hidden)
		}
		view["graph_export"] = out
	}
}

// kgAnswer says a KG with where it is copied.
func (c *call) kgAnswer(kg graph.KG) (map[string]any, bool) {
	head, err := c.s.kgs.Head(c.r.Context(), kg.ID)
	if err != nil {
		c.failErr(err)
		return nil, false
	}
	whole, p := c.v().read.WholeKG(c.r.Context(), kgread.Request{Subject: c.subject, KG: c.r.PathValue("kg")})
	if p != nil {
		c.failProblem(p)
		return nil, false
	}
	view := kgView(kg, head, whole)
	if !c.addHistory(view, kg, whole) {
		return nil, false
	}
	c.graphViews(kg, view, whole)
	c.addAdminViews(kg, view)
	return view, true
}

// kgChangeBody is the body of PATCH /v1/kgs/{kg}: graph_store is the one thing a KG lets be changed here.
type kgChangeBody struct {
	GraphStore json.RawMessage `json:"graph_store"`
}

// changeKG serves PATCH /v1/kgs/{kg}: the KG is copied into the graph store named, or into none (null); a KG that is not there is made when
// it is main, which a run would make as well.
func (c *call) changeKG() {
	svc, ok := c.graphService()
	if !ok || !c.graphReady() {
		return
	}
	var body kgChangeBody
	if !c.readBody(&body) {
		return
	}
	var to *KGGraphRef
	switch raw := strings.TrimSpace(string(body.GraphStore)); {
	case raw == "":
		c.fail("invalid_input.field", nil, field("/graph_store", "invalid_input.field_required", map[string]any{}))
		return
	case raw != "null":
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		to = &KGGraphRef{}
		if err := dec.Decode(to); err != nil {
			c.fail("invalid_input.field", nil, field("/graph_store", "invalid_input.field_format", map[string]any{"expected": "an object with id and graph, or null"}))
			return
		}
		if !graphStoreID.MatchString(to.Store) {
			c.fail("invalid_input.field", nil, field("/graph_store/id", "invalid_input.field_format", map[string]any{"expected": "an id of a graph store"}))
			return
		}
	}
	ref := c.r.PathValue("kg")
	if !c.kgIfMatch(ref) {
		return
	}
	kg, err := svc.BindKG(c.r.Context(), ref, to)
	if err != nil {
		c.graphError(err, "kg", ref)
		return
	}
	store := ""
	if to != nil {
		store = to.Store
	}
	c.audit("kg_graph_store_changed", "kg", kg.ID.String(), "store_id", store)
	view, ok := c.kgAnswer(kg)
	if !ok {
		return
	}
	c.ok(view, map[string]any{"allowed_actions": c.allowedActions("kg", kg.ID.String())})
}

// rebuildKGGraph serves POST /v1/kgs/{kg}/graph-store:rebuild: the whole copy starts in the background and the answer is the KG, 202.
func (c *call) rebuildKGGraph() {
	svc, ok := c.graphService()
	if !ok || !c.graphReady() || !c.readIdempotent(&struct{}{}) {
		return
	}
	ref := c.r.PathValue("kg")
	kg, err := svc.RebuildKG(c.r.Context(), ref)
	if err != nil {
		c.graphError(err, "kg", ref)
		return
	}
	c.audit("kg_graph_store_rebuild_asked", "kg", kg.ID.String())
	view, ok := c.kgAnswer(kg)
	if !ok {
		return
	}
	if out, is := view["graph_export"].(map[string]any); is { // a copy that ended before this answer was made was still asked for now
		out["running"] = true
	}
	c.w.Header().Set("Location", "/v1/kgs/"+kg.ID.String())
	c.accepted(view, map[string]any{"allowed_actions": c.allowedActions("kg", kg.ID.String())})
}
