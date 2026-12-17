package httpapi

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/consumers"
	"github.com/ysk6506/praxium/backend/internal/lineage"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// Who reads what (ADR-0201, REQ-186, REQ-189): the history of the callers that read the KG, made from the audit record; the types, attributes and
// feeds that nobody read; and, in what-depends, the callers and the saved queries a change reaches. The admin and the auditor read them: the history
// says what each account looked at.

func usageRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/usage-records", grantReaders, (*call).listUsageRecords),
		get("/v1/unread-items", grantReaders, (*call).unreadItems),
		get("/v1/kgs/{kg}/flapping-states", flapReaders, (*call).flappingStates),
	}
}

// flapReaders read which states of a KG flap: the operator watches the states, and the admin and the auditor read all of the history.
var flapReaders = []string{string(access.RoleAdmin), string(access.RoleAuditor), string(access.RoleOperator)}

// groupRoot is the type that every group of redundant parts is a kind of: a pair, a bundle, a quorum.
const groupRoot = "RedundancyGroup"

// usageWindow reads the window of a question: days (the last so many days, 30 when nothing is given), or since and until (RFC 3339), which win.
func (c *call) usageWindow(q map[string]string) (since, until time.Time, ok bool) {
	now := c.s.clock.Now()
	days := consumers.DefaultDays
	if v := q["days"]; v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 3650 {
			c.fail("invalid_input.param_invalid", map[string]any{"param": "days", "expected": "a number of days from 1 to 3650"})
			return since, until, false
		}
		days = n
	}
	since = now.AddDate(0, 0, -days)
	for key, dst := range map[string]*time.Time{"since": &since, "until": &until} {
		if v := q[key]; v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				c.fail("invalid_input.param_invalid", map[string]any{"param": key, "expected": "a time in RFC 3339"})
				return since, until, false
			}
			*dst = t.UTC()
		}
	}
	return since.UTC(), until, true
}

func windowMeta(h *consumers.History) map[string]any {
	return map[string]any{"since": timeText(h.Since), "until": timeText(h.Until), "lines_read": h.Lines, "truncated": h.Truncated, "truncated_records": h.TruncatedRecords,
		"ad_hoc_statements": h.AdHoc}
}

// history reads the window from the audit record; a server with no record answers not found, as the record's own route does.
func (c *call) history(q map[string]string) (*consumers.History, bool) {
	if c.s.audits == nil {
		c.notFound("resource", c.r.URL.Path)
		return nil, false
	}
	since, until, ok := c.usageWindow(q)
	if !ok {
		return nil, false
	}
	h, err := consumers.Collect(c.r.Context(), c.s.audits, since, until)
	if err != nil {
		c.s.log.Error("the audit record could not be read for the history", "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", nil)
		return nil, false
	}
	return h, true
}

func (c *call) usageView(u consumers.Use) map[string]any {
	return map[string]any{"actor": u.Actor, "actor_kind": textOrNil(u.ActorKind), "channel": u.Channel, "kind": u.Kind, "object_type": textOrNil(u.Type),
		"attribute": textOrNil(u.Attribute), "saved_query": textOrNil(u.SavedQuery), "kgs": c.kgRefList(u.KGs), "reads": u.Reads,
		"first_read_at": timeText(u.FirstAt), "last_read_at": timeText(u.LastAt)}
}

// listUsageRecords serves GET /v1/usage-records: which caller read which type, attribute or saved query in a window, how often, and when it first
// and last did.
func (c *call) listUsageRecords() {
	h, ok := c.history(c.windowParams())
	if !ok {
		return
	}
	d := &listDef{
		filters: map[string][]string{"actor": opsEqIn, "channel": opsEqIn, "kind": opsEqIn, "object_type": opsEqIn, "attribute": opsEqIn, "saved_query": opsEqIn},
		sorts:   []string{"actor", "reads", "last_read_at"}, defSort: []string{"actor"},
	}
	for _, u := range h.Uses() {
		id := u.Actor + "|" + u.Channel + "|" + u.Kind + "|" + u.Type + "|" + u.Attribute + "|" + u.SavedQuery
		d.rows = append(d.rows, row{id: id, out: c.usageView(u), vals: map[string]any{"actor": u.Actor, "channel": u.Channel, "kind": u.Kind, "object_type": u.Type,
			"attribute": u.Attribute, "saved_query": u.SavedQuery, "reads": u.Reads, "last_read_at": u.LastAt.UTC().Format(time.RFC3339)}})
	}
	d = finishFields(d, "actor", "actor_kind", "channel", "kind", "object_type", "attribute", "saved_query", "kgs", "reads", "first_read_at", "last_read_at")
	c.serveList(d, "", "", map[string]any{"window": windowMeta(h)}, usageParams...)
}

// usageParams are the parameters of the window, which the lists and the question of the unread take besides their own.
var usageParams = []string{"days", "since", "until"}

// windowParams are the values of the parameters of the window in the query.
func (c *call) windowParams() map[string]string {
	out := map[string]string{}
	q := c.r.URL.Query()
	for _, k := range usageParams {
		if v := q.Get(k); v != "" {
			out[k] = v
		}
	}
	return out
}

// savedQueryReads works out from the text of every saved query what it reads. A server that serves no queries gives none.
func (c *call) savedQueryReads(ctx context.Context) consumers.QueryReads {
	if c.s.qsvc == nil {
		return nil
	}
	list, err := c.s.qsvc.SavedQueries(ctx)
	if err != nil {
		return nil
	}
	reg := c.v().read.Registry
	out := consumers.QueryReads{}
	for _, q := range list {
		var doc struct {
			SQL string `json:"sql"`
		}
		if json.Unmarshal(q.Doc, &doc) != nil {
			continue
		}
		if reads := consumers.StaticReads(doc.SQL, reg); len(reads) > 0 {
			out[q.ID] = reads
		}
	}
	return out
}

// isGroupType says whether an object type is a group of redundant parts: the root of the groups or a kind of it.
func (c *call) isGroupType(name string) bool {
	reg := c.v().read.Registry
	if reg == nil {
		return false
	}
	root, ok := reg.ObjectTypeByName(groupRoot)
	if !ok {
		return false
	}
	t, ok := reg.ObjectTypeByName(name)
	return ok && reg.IsSubtypeOf(t.ID, root.ID)
}

// unreadItems serves GET /v1/unread-items: the types, attributes and feeds of the definitions that no caller read in the window. A saved query that was
// called counts as reading what its text names; a free-form statement names nothing, so the answer says how many there were. When the history lost lines
// (a kind of line past its bound) nothing is judged unread: what no kept line read is in `undetermined` (ADR-0209).
func (c *call) unreadItems() {
	svc, ok := c.itemsService()
	if !ok {
		return
	}
	h, ok := c.history(c.windowParams())
	if !ok {
		return
	}
	g, err := svc.Lineage(c.r.Context())
	if err != nil {
		c.itemsError(err)
		return
	}
	p := g.Produced()
	prod := consumers.Produced{Types: p.Types}
	for _, a := range p.Attributes {
		prod.Attributes = append(prod.Attributes, consumers.AttributeRef{Type: a.Type, Attribute: a.Attribute})
	}
	for _, f := range p.Feeds {
		prod.Feeds = append(prod.Feeds, consumers.FeedRef{ID: f.ID, ObjectType: f.ObjectType, ItemID: f.ItemID, Attributes: f.Attributes})
	}
	meta := map[string]any{"window": windowMeta(h), "definition_set": setView(DefinitionSetRef{No: g.SetNo, Hash: g.SetHash})}
	c.serveRows(unreadRows(h.UnreadOf(prod, c.savedQueryReads(c.r.Context()))), "", meta, usageParams...)
}

// unreadRows makes the one list of the unread: a row for each type, attribute or feed, with `status` unread (no use of the window read it) or undetermined (the history
// lost lines, so that nobody read it is not known). The members that do not fit a kind are null.
func unreadRows(u consumers.Unread) []map[string]any {
	out := []map[string]any{}
	add := func(status string, types []string, attrs []consumers.AttributeRef, feeds []consumers.FeedRef) {
		for _, t := range types {
			out = append(out, map[string]any{"kind": "object_type", "status": status, "object_type": t, "attribute": nil, "feed_id": nil, "item_id": nil, "feed_attributes": nil})
		}
		for _, a := range attrs {
			out = append(out, map[string]any{"kind": "attribute", "status": status, "object_type": a.Type, "attribute": a.Attribute, "feed_id": nil, "item_id": nil, "feed_attributes": nil})
		}
		for _, f := range feeds {
			out = append(out, map[string]any{"kind": "feed", "status": status, "object_type": f.ObjectType, "attribute": nil, "feed_id": f.ID, "item_id": textOrNil(f.ItemID),
				"feed_attributes": nonNilStrings(f.Attributes)})
		}
	}
	add("unread", u.Types, u.Attributes, u.Feeds)
	add("undetermined", u.Undetermined.Types, u.Undetermined.Attributes, u.Undetermined.Feeds)
	return out
}

// impactWithReaders is the answer of what-depends with the callers it reaches: the impact, and when the reader may see the history and the server keeps
// one, who reads what the change reaches.
type impactWithReaders struct {
	lineage.Impact
	Readers map[string]any `json:"readers,omitempty"`
}

// readersOf says, for the types a change reaches, who reads them (REQ-186). It is only for the admin and the auditor, and only when the server has an
// audit record; the second result says whether the answer holds it, the third that the call failed and has been answered.
func (c *call) readersOf(impact lineage.Impact, days int) (readers map[string]any, included, failed bool) {
	if c.s.audits == nil || !c.subject.HoldsAny(access.RoleAdmin, access.RoleAuditor) {
		return nil, false, false
	}
	q := map[string]string{}
	if days > 0 {
		q["days"] = strconv.Itoa(days)
	}
	h, ok := c.history(q)
	if !ok {
		return nil, false, true
	}
	var aff []consumers.Affected
	for _, t := range impact.Types {
		aff = append(aff, consumers.Affected{Type: t.Name, Attributes: t.Attributes})
	}
	r := h.ReadersOf(aff, c.savedQueryReads(c.r.Context()), c.isGroupType)
	consumersOut := make([]map[string]any, 0, len(r.Consumers))
	for _, x := range r.Consumers {
		consumersOut = append(consumersOut, map[string]any{"actor": x.Actor, "actor_kind": textOrNil(x.ActorKind), "channels": nonNilStrings(x.Channels), "reads": x.Reads,
			"last_read_at": timeText(x.LastReadAt), "object_types": nonNilStrings(x.Types), "attributes": nonNilStrings(x.Attributes)})
	}
	queries := make([]map[string]any, 0, len(r.SavedQueries))
	for _, x := range r.SavedQueries {
		queries = append(queries, map[string]any{"id": x.ID, "calls": x.Calls, "last_called_at": timeText(x.LastCalledAt), "callers": nonNilStrings(x.Callers),
			"object_types": nonNilStrings(x.Types), "groups": nonNilStrings(x.Groups)})
	}
	groups := make([]map[string]any, 0, len(r.Groups))
	for _, x := range r.Groups {
		groups = append(groups, map[string]any{"object_type": x.Type, "consumers": nonNilStrings(x.Consumers), "saved_queries": nonNilStrings(x.SavedQueries)})
	}
	return map[string]any{"window": windowMeta(h), "consumers": consumersOut, "saved_queries": queries, "groups": groups}, true, false
}

// flappingStates serves GET /v1/kgs/{kg}/flapping-states: the states (volatile attributes) that turned over and over in the last changes or sealed
// versions of the KG, counted by object type and attribute (REQ-189).
func (c *call) flappingStates() {
	if !c.graphReady() {
		return
	}
	q, ok := c.lineageParams("changes", "versions", "min_flips", "limit", "cursor")
	if !ok {
		return
	}
	var in query.FlappingInput
	for name, dst := range map[string]*int{"changes": &in.Changes, "versions": &in.Versions, "min_flips": &in.MinFlips} {
		if v := q[name]; v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				c.fail("invalid_input.param_invalid", map[string]any{"param": name, "expected": "a whole number from 1"})
				return
			}
			*dst = n
		}
	}
	ans, p := c.v().read.Flapping(c.r.Context(), c.request(), in)
	if p != nil {
		c.failProblem(p)
		return
	}
	data, meta := listOut(ans.Data, ans.Meta)
	var reason any
	if truncated, _ := meta["window_truncated"].(bool); truncated {
		reason = "window_truncated"
	}
	cut, _ := reason.(string)
	c.serveRows(rowsOfValues(data), cut, meta, "changes", "versions", "min_flips")
}
