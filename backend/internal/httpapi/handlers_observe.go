package httpapi

import (
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The health of the data (ADR-0203, REQ-180 to REQ-182, REQ-187, REQ-150): the catalog of the metrics, the raw signals, the health of the sources, datasets,
// feeds, types and attributes of a KG with its reasons, the objectives and where they stand, and the predefined queries health and quality. Every read of the
// health asks the one place that judges what a caller may see (kgread.Service.ObserveScope), the same as the reads of the KG.

func observeRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/metrics", reader, (*call).listMetrics),
		post("/v1/metrics:query", reader, (*call).queryMetrics),
		get("/v1/objectives", reader, (*call).listObjectives),
		get("/v1/kgs/{kg}/health", reader, (*call).listHealth),
		get("/v1/kgs/{kg}/health/{resource_kind}/{resource_id}", reader, (*call).healthOne),
		post("/v1/kgs/{kg}/queries:health", reader, (*call).askHealth),
		post("/v1/kgs/{kg}/queries:quality", reader, (*call).askQuality),
	}
}

// observeReady answers server.unavailable when the server does not judge the health.
func (c *call) observeReady() bool {
	if p := c.v().read.ReadyObserve(); p != nil {
		c.failProblem(p)
		return false
	}
	return true
}

// listMetrics serves GET /v1/metrics: the closed list of the metrics, with the area, the kind, the unit and the resources of each.
func (c *call) listMetrics() {
	d := &listDef{filters: map[string][]string{"area": opsEqIn, "kind": opsEqIn, "resource_kind": opsEqIn, "window": opsEqIn, "name": opsEqIn},
		sorts: []string{"name", "area"}, defSort: []string{"name"}}
	for _, m := range observe.Catalog() {
		d.rows = append(d.rows, row{id: m.Name, out: m.View(), vals: map[string]any{"name": m.Name, "area": m.Area, "kind": m.Kind, "resource_kind": m.Resources, "window": m.Window}})
	}
	d = finishFields(d, "name", "area", "kind", "unit", "resource_kinds", "window", "meaning")
	c.serveList(d, "", bodyETag, nil)
}

// metricsQueryBody is the body of POST /v1/metrics:query: which points of which metrics of which resource of which KG over which time.
type metricsQueryBody struct {
	KG           string   `json:"kg"`
	Metrics      []string `json:"metrics"`
	ResourceKind string   `json:"resource_kind"`
	ResourceID   string   `json:"resource_id"`
	DetailKey    string   `json:"detail_key"`
	Since        string   `json:"since"`
	Until        string   `json:"until"`
	Limit        int      `json:"limit"`
	// Cursor is the next_cursor of a page of the same query: the points after the last point of that page.
	Cursor string `json:"cursor"`
}

// seriesQuery checks the body and makes the query of the points; what is wrong is the field that says it.
func (b metricsQueryBody) seriesQuery() (observe.SeriesQuery, *fieldError) {
	var q observe.SeriesQuery
	bad := func(ptr, code string, params map[string]any) (observe.SeriesQuery, *fieldError) {
		fe := field(ptr, code, params)
		return q, &fe
	}
	for i, m := range b.Metrics {
		if _, ok := observe.MetricByName(m); !ok {
			return bad("/metrics/"+strconv.Itoa(i), "invalid_input.field", map[string]any{"reason": "the metric is not in the catalog (GET /v1/metrics)"})
		}
	}
	if (b.ResourceKind == "") != (b.ResourceID == "") {
		return bad("/resource_id", "invalid_input.field", map[string]any{"reason": "resource_kind and resource_id come together"})
	}
	if b.Limit < 0 || b.Limit > 1000 {
		return bad("/limit", "invalid_input.field", map[string]any{"reason": "the limit is from 1 to 1000"})
	}
	q = observe.SeriesQuery{Metrics: b.Metrics, Kind: b.ResourceKind, ID: b.ResourceID, Detail: b.DetailKey, Limit: b.Limit}
	for name, dst := range map[string]*time.Time{"since": &q.Since, "until": &q.Until} {
		text := map[string]string{"since": b.Since, "until": b.Until}[name]
		if text == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, text)
		if err != nil {
			return bad("/"+name, "invalid_input.field_format", map[string]any{"expected": "a time in RFC 3339"})
		}
		*dst = t.UTC()
	}
	return q, nil
}

// queryMetrics serves POST /v1/metrics:query: the points of the closed list of metrics that the caller sees, newest first.
func (c *call) queryMetrics() {
	if !c.observeReady() {
		return
	}
	var b metricsQueryBody
	if !c.readBody(&b) {
		return
	}
	q, bad := b.seriesQuery()
	if bad != nil {
		c.fail("invalid_input.field", nil, *bad)
		return
	}
	req := c.request()
	req.KG = b.KG
	if req.KG == "" {
		req.KG = "main"
	}
	fp := fingerprint(req.KG, strings.Join(b.Metrics, ","), b.ResourceKind, b.ResourceID, b.DetailKey, b.Since, b.Until, strconv.Itoa(b.Limit))
	if b.Cursor != "" {
		cur, status := decodeCursor(b.Cursor, metricsCursorGeneration, fp)
		place, ok := metricsPlace(cur)
		if status != cursorOK || !ok {
			c.fail("invalid_input.cursor_invalid", nil)
			return
		}
		q.After = &place
	}
	points, truncated, p := c.v().read.Signals(c.r.Context(), req, q)
	if p != nil {
		c.failProblem(p)
		return
	}
	items := make([]map[string]any, 0, len(points))
	for _, sg := range points {
		items = append(items, sg.View())
	}
	var next any
	if truncated && len(points) > 0 {
		at := observe.PlaceOf(points[len(points)-1])
		next = encodeCursor(cursorBody{Gen: metricsCursorGeneration, Query: fp, ID: at.At.Format(time.RFC3339Nano),
			Keys: []string{strconv.FormatInt(at.Run, 10), at.Kind, at.ID, at.Metric, at.Detail}})
	}
	c.ok(items, map[string]any{"kg": req.KG, "truncated": truncated, "result_complete": c.pagedComplete(nil, len(items), next, false, nil)})
}

// metricsCursorGeneration is the generation the cursor of the points is issued at: the points of the past do not change, so a cursor does not go stale.
const metricsCursorGeneration = "metrics"

// metricsPlace is the place of a point a cursor of the points holds.
func metricsPlace(cur cursorBody) (observe.SignalPlace, bool) {
	at, err := time.Parse(time.RFC3339Nano, cur.ID)
	if err != nil || len(cur.Keys) != 5 {
		return observe.SignalPlace{}, false
	}
	run, err := strconv.ParseInt(cur.Keys[0], 10, 64)
	if err != nil {
		return observe.SignalPlace{}, false
	}
	return observe.SignalPlace{At: at.UTC(), Run: run, Kind: cur.Keys[1], ID: cur.Keys[2], Metric: cur.Keys[3], Detail: cur.Keys[4]}, true
}

// kgQuery is the KG a read names in its query (the objectives are not under a KG): main when it names none.
func (c *call) kgQuery() string {
	if v := c.r.URL.Query().Get("kg"); v != "" {
		return v
	}
	return "main"
}

// listObjectives serves GET /v1/objectives: the objectives of the definition store with where each stands in a KG over its period (REQ-182).
func (c *call) listObjectives() {
	if !c.observeReady() {
		return
	}
	req := c.request()
	req.KG = c.kgQuery()
	list, p := c.v().read.Objectives(c.r.Context(), req)
	if p != nil {
		c.failProblem(p)
		return
	}
	d := &listDef{filters: map[string][]string{"kind": opsEqIn, "state": opsEqIn, "severity": opsEqIn, "target_kind": opsEqIn, "target_id": opsEqIn},
		sorts: []string{"objective_id", "miss_ratio", "state"}, defSort: []string{"objective_id"}}
	for _, st := range list {
		o := st.Objective
		d.rows = append(d.rows, row{id: o.ID, out: st.View(), vals: map[string]any{"objective_id": o.ID, "kind": o.Kind, "state": st.State, "severity": o.Severity,
			"target_kind": o.Target.Kind, "target_id": o.Target.ID, "miss_ratio": st.MissRatio}})
	}
	d = finishFields(d, "objective_id", "target", "kind", "threshold", "severity", "period", "allowed_miss", "met", "missed", "unknown", "miss_ratio", "unknown_share", "budget_left", "state", "latest")
	c.serveList(d, "", bodyETag, map[string]any{"kg": req.KG}, "kg")
}

// listHealth serves GET /v1/kgs/{kg}/health: the health of what the caller sees in the KG with the summary by state (REQ-181).
func (c *call) listHealth() {
	if !c.observeReady() {
		return
	}
	v, p := c.v().read.Health(c.r.Context(), c.request())
	if p != nil {
		c.failProblem(p)
		return
	}
	d := &listDef{filters: map[string][]string{"resource_kind": opsEqIn, "health_state": opsEqIn, "own_state": opsEqIn, "resource_id": opsEqIn},
		sorts: []string{"resource_kind", "resource_id", "health_state", "since"}, defSort: []string{"resource_kind", "resource_id"}}
	for _, r := range v.Rows {
		d.rows = append(d.rows, row{id: r.Kind + "/" + r.ID, out: r.View(), vals: map[string]any{"resource_kind": r.Kind, "resource_id": r.ID, "health_state": r.State,
			"own_state": r.Own, "since": r.Since.UTC().Format(time.RFC3339)}})
	}
	d = finishFields(d, "resource_kind", "resource_id", "health_state", "own_state", "checks", "cause_refs", "since", "evaluated_at", "definition_set")
	extra := healthExtra(v)
	c.serveList(d, "", bodyETag, extra)
}

// healthExtra is what rides beside the health list: the summary by state and whether something is hidden from the caller.
func healthExtra(v observe.HealthView) map[string]any {
	states := map[string]int{}
	for _, st := range []string{observe.Healthy, observe.Degraded, observe.Failing, observe.Paused, observe.Unknown, observe.AffectedUpstream} {
		states[st] = v.ByState[st]
	}
	m := map[string]any{"kg": v.KG, "summary": map[string]any{"total": len(v.Rows), "by_state": states}, "some_hidden": v.AnyHid}
	if v.Hidden != nil {
		m["hidden_count"] = *v.Hidden
	}
	return m
}

// healthOne serves GET /v1/kgs/{kg}/health/{resource_kind}/{resource_id}: one resource with its checks, the roots of its state and what is downstream.
func (c *call) healthOne() {
	if !c.observeReady() {
		return
	}
	d, p := c.v().read.HealthOf(c.r.Context(), c.request(), c.r.PathValue("resource_kind"), c.r.PathValue("resource_id"))
	if p != nil {
		c.failProblem(p)
		return
	}
	c.ok(d.View(), map[string]any{"kg": d.Row.KG})
}

// askHealth serves POST /v1/kgs/{kg}/queries:health.
func (c *call) askHealth() {
	res, p := c.v().read.AskHealth(c.r.Context(), c.request(), c.body())
	c.answer(res.Data, res.Meta, p)
}

// askQuality serves POST /v1/kgs/{kg}/queries:quality.
func (c *call) askQuality() {
	res, p := c.v().read.AskQuality(c.r.Context(), c.request(), c.body())
	c.answer(res.Data, res.Meta, p)
}
