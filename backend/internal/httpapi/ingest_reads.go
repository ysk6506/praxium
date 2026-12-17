package httpapi

import (
	"fmt"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The reads of the sources and of the list of runs (ADR-0135): the closed grammar of the lists (rest-api.md 3-3, 3-4) over what the
// service gives.

// runListDef is what the list of runs may be filtered, sorted and cut by. The runs come newest first (-id) unless a sort says otherwise; the id is the number of the
// run, and the time a run started rises with it, so -started_at is the same order.
var runListDef = &listDef{
	filters: map[string][]string{"kg": {"equals"}, "source_id": {"equals"}, "stage": opsEqIn},
	sorts:   []string{"id", "started_at", "updated_at", "stage", "kg", "source_id"},
	outFields: []string{"id", "kg", "kg_alias", "source_id", "kind", "trigger", "apply_mode", "apply_mode_reason", "stage", "started_at", "updated_at", "ended_at", "end", "accept", "cancel_asked_at", "report",
		"guard", "warnings", "times", "review"},
}

// runCursorGeneration is the generation the cursor of a list of runs is issued at: a list of runs has no state that makes a cursor stale,
// since it goes on from a run number (or from the keys of the last run, in a list sorted another way).
const runCursorGeneration = "sync-runs"

// maxRunPages is how many pages of the service one page of the list of runs reads to fill itself when the scope of the caller leaves some of them out.
const maxRunPages = 20

// runWindow is how many of the newest runs a caller may read sorted another way than newest first, or counted: the list of runs grows without end, and the
// answer says it when it was cut at this number (reason sort_window), and gives no total then.
const runWindow = 5000

// newestFirst says whether the sort of a list of runs is the order the service gives: none, or the number of the run or the time it started, falling.
func newestFirst(keys []sortKey) bool {
	return len(keys) == 0 || len(keys) == 1 && keys[0].desc && (keys[0].field == "id" || keys[0].field == "started_at")
}

// listSyncRuns serves GET /v1/sync-runs: a page of the runs the filter picks, newest first unless sorted. The cursor holds the number of the last run of
// the page. total=true counts the runs the caller reads (up to runWindow of them).
func (c *call) listSyncRuns() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	lq, fail := parseListQuery(c.r.URL.Query(), runListDef)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	f, ok := c.runFilter(lq)
	if !ok {
		return
	}
	sees := c.newSight()
	if !newestFirst(lq.sort) {
		c.sortedRuns(svc, sees, f, lq)
		return
	}
	f.Limit = min(lq.limit+1, ingestsvc.MaxPage)
	fp := lq.fingerprint()
	if !c.runsAfter(lq.cursor, fp, &f) {
		return
	}
	kept, next, ok := c.runsSeen(svc, sees, f, lq.limit, fp)
	if !ok {
		return
	}
	items := make([]map[string]any, 0, len(kept))
	for _, r := range kept {
		items = append(items, project(c.runOut(sees.shown(r)), lq.fields))
	}
	var total any
	if lq.total {
		if total, ok = c.runsTotal(svc, sees, f); !ok {
			return
		}
	}
	c.listOK(bodyETag, items, map[string]any{"result_complete": c.pagedComplete(total, len(items), next, false, nil)})
}

// runsAfter takes the number of the run a page goes on after out of the cursor into the filter (nothing to do without a cursor). It answers the call itself
// when the cursor is not one this list issued for this query.
func (c *call) runsAfter(text, fp string, f *ingestsvc.Filter) bool {
	if text == "" {
		return true
	}
	cur, status := decodeCursor(text, runCursorGeneration, fp)
	before, err := strconv.ParseInt(cur.ID, 10, 64)
	if status != cursorOK || err != nil || before < 1 {
		c.fail("invalid_input.cursor_invalid", nil)
		return false
	}
	f.Before = before
	return true
}

// runsTotal counts the runs the filter picks and the caller reads, up to runWindow of them: nil when there are more than that.
func (c *call) runsTotal(svc IngestService, sees *sight, f ingestsvc.Filter) (any, bool) {
	f.Before, f.Limit = 0, ingestsvc.MaxPage
	whole, exact, ok := c.runsScan(svc, sees, f, runWindow)
	if !ok || !exact {
		return nil, ok
	}
	return len(whole), true
}

// pagedComplete is the result_complete of a list that counts only when asked (PageComplete): total is null when it was not asked or cannot be counted.
// A count above the server's total_cap is the cap and total_relation "gte" (ADR-0241); a total that is null has no relation.
func (c *call) pagedComplete(total any, returned int, next any, truncated bool, reason any) map[string]any {
	var relation any
	if n, ok := total.(int); ok {
		total, relation = c.cappedTotal(n)
	}
	return map[string]any{"total": total, "total_relation": relation, "returned": returned, "truncated": truncated, "reason": reason, "next_cursor": next, "has_more": next != nil}
}

// cappedTotal cuts a count at the server's total_cap and says how the number relates to the real count.
func (c *call) cappedTotal(n int) (int, string) { return query.CapTotal(n, c.s.totalCap) }

// sortedRuns serves the list of runs sorted another way than newest first: the newest runWindow runs the caller reads are sorted in memory and cut by the
// cursor of the keys, the way the lists of the registry are. A list the window cut says so (truncated, reason sort_window) and has no total.
func (c *call) sortedRuns(svc IngestService, sees *sight, f ingestsvc.Filter, lq *listQuery) {
	runs, exact, ok := c.runsScan(svc, sees, f, runWindow)
	if !ok {
		return
	}
	def := &listDef{sorts: runListDef.sorts, outFields: runListDef.outFields}
	for _, r := range runs {
		def.rows = append(def.rows, row{id: fmt.Sprintf("%020d", r.ID), out: c.runOut(sees.shown(r)), vals: map[string]any{
			"id": int(r.ID), "started_at": timeText(r.StartedAt), "updated_at": timeText(r.UpdatedAt), "stage": string(r.Stage), "kg": r.KG, "source_id": r.Source}})
	}
	lq.frozenFP, lq.filters = lq.fingerprint(), nil // the service has applied the filters, and the cursor still holds them
	pg, fail, cerr := def.run(lq, runCursorGeneration)
	if fail != nil || cerr != cursorOK {
		c.fail("invalid_input.cursor_invalid", nil)
		return
	}
	items := pg.items
	if items == nil {
		items = []map[string]any{}
	}
	var next, total, reason any
	if pg.next != "" {
		next = pg.next
	}
	if exact {
		total = pg.total
	} else {
		reason = "sort_window"
	}
	c.listOK(bodyETag, items, map[string]any{"result_complete": c.pagedComplete(total, len(items), next, !exact, reason)})
}

// runsScan reads the runs the caller may read, newest first, up to max of them. exact is false when there were more.
func (c *call) runsScan(svc IngestService, sees *sight, f ingestsvc.Filter, max int) ([]ingestsvc.Run, bool, bool) {
	var all []ingestsvc.Run
	for pages := 0; pages < max/ingestsvc.MaxPage+maxRunPages; pages++ {
		page, err := svc.List(c.r.Context(), f)
		if err != nil {
			c.ingestError(err, ingestRef{kg: f.KG})
			return nil, false, false
		}
		for _, r := range page.Runs {
			if sees.run(r) {
				all = append(all, r)
			}
		}
		if len(all) > max {
			return all[:max], false, true
		}
		if page.Next <= 0 {
			return all, true, true
		}
		f.Before = page.Next
	}
	return all, false, true
}

// runsSeen reads the page of runs the caller may read. The runs a caller reads are those of the sources and the KGs its grants cover (REQ-1232). The service
// pages by run number (ingestsvc.MaxPage at a time), so a page is filled from as many of its pages as it takes (up to maxRunPages more than the limit needs
// when the scope leaves some out). One run more than the page holds is read to know whether another page follows, so that the cursor is given only when it does.
func (c *call) runsSeen(svc IngestService, sees *sight, f ingestsvc.Filter, want int, fp string) ([]ingestsvc.Run, any, bool) {
	var kept []ingestsvc.Run
	cursor := func(id int64) any {
		return encodeCursor(cursorBody{Gen: runCursorGeneration, Query: fp, ID: strconv.FormatInt(id, 10)})
	}
	for pages := 0; ; pages++ {
		page, err := svc.List(c.r.Context(), f)
		if err != nil {
			c.ingestError(err, ingestRef{kg: f.KG})
			return nil, nil, false
		}
		for _, r := range page.Runs {
			if sees.run(r) {
				kept = append(kept, r)
			}
		}
		if len(kept) > want {
			kept = kept[:want]
			return kept, cursor(kept[len(kept)-1].ID), true
		}
		if page.Next <= 0 {
			return kept, nil, true
		}
		if pages+1 >= maxRunPages+want/ingestsvc.MaxPage {
			return kept, cursor(page.Next), true
		}
		f.Before = page.Next
	}
}

// runFilter turns the filters of a list of runs into the filter of the service. A value that is no source id and no stage can match no run,
// and is refused as a value of the parameter.
func (c *call) runFilter(lq *listQuery) (ingestsvc.Filter, bool) {
	f := ingestsvc.Filter{Limit: ingestsvc.MaxPage}
	for _, cond := range lq.filters {
		if !runFilterValue(cond) {
			c.fail("invalid_input.param_invalid", map[string]any{"param": "filter[" + cond.field + "][" + cond.op + "]"})
			return f, false
		}
		switch cond.field {
		case "kg":
			f.KG = cond.values[0]
		case "source_id":
			f.Source = cond.values[0]
		default:
			f.Stages = append(f.Stages, cond.values...)
		}
	}
	return f, true
}

// runFilterValue says whether the values of a filter of the list of runs can match a run: one value for equals, the KG named, the source
// an id, the stage one of the stages.
func runFilterValue(cond condition) bool {
	if len(cond.values) == 0 || (cond.op == "equals" && len(cond.values) != 1) {
		return false
	}
	for _, v := range cond.values {
		switch {
		case cond.field == "source_id" && !ingestsvc.ValidID(v):
			return false
		case cond.field == "stage" && !contains(ingestsvc.StageNames(), v):
			return false
		}
	}
	return true
}

// sourceList is the sources as a list the closed grammar reads: filtered by the adapter, sorted by the name (the id comes last).
func (c *call) sourceList(sources []ingestsvc.SourceInfo) *listDef {
	d := &listDef{
		filters:   map[string][]string{"adapter": opsEqIn},
		sorts:     []string{"name"},
		outFields: []string{"adapter", "breaker_open_until", "collector", "connection", "datasets", "disabled", "held", "id", "kafka", "last_run", "name", "paused", "revision", "windows"},
	}
	for _, s := range sources {
		d.rows = append(d.rows, row{id: s.ID, out: c.sourceOut(s), vals: map[string]any{"adapter": s.Adapter, "name": s.Name}})
	}
	return d
}

// listSources serves GET /v1/sources.
func (c *call) listSources() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	sources, err := svc.Sources(c.r.Context())
	if err != nil {
		c.ingestError(err, ingestRef{})
		return
	}
	// the sources a caller reads are those in the source scope of its grants (REQ-1232)
	sees := c.newSight()
	kept := sources[:0:0]
	for _, s := range sources {
		if sees.source(s.ID) {
			kept = append(kept, s)
		}
	}
	def := c.sourceList(kept)
	for _, r := range def.rows {
		c.addSourceControl(r.out, r.id)
	}
	c.serveList(def, "sources", bodyETag, nil)
}

// getSource serves GET /v1/sources/{source_id}.
func (c *call) getSource() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	id := c.r.PathValue("source_id")
	source, err := svc.Source(c.r.Context(), id)
	if err != nil {
		c.ingestError(err, ingestRef{source: id})
		return
	}
	if !c.newSight().source(id) {
		c.notFound("source", id)
		return
	}
	view := c.sourceOut(source)
	c.addSourceControl(view, id)
	if c.notModified(tagOf(view)) {
		return
	}
	c.ok(view, map[string]any{"allowed_actions": []allowedAction{c.ingestAction("start", "source", id, true)}})
}
