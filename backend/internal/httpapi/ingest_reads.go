package httpapi

import (
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// The reads of the sources and of the list of runs (ADR-0135): the closed grammar of the lists (rest-api.md 3-3, 3-4) over what the
// service gives.

// runListDef is what the list of runs may be filtered by. It has no sort and no fields: the runs come newest first, whole.
var runListDef = &listDef{filters: map[string][]string{"kg": {"equals"}, "source_id": {"equals"}, "stage": opsEqIn}}

// runCursorGeneration is the generation the cursor of a list of runs is issued at: a list of runs has no state that makes a cursor stale,
// since it goes on from a run number.
const runCursorGeneration = "sync-runs"

// maxRunPages is how many pages of the service one page of the list of runs reads to fill itself when the scope of the caller leaves some of them out.
const maxRunPages = 20

// listSyncRuns serves GET /v1/sync-runs: a page of the runs the filter picks, newest first. The cursor holds the number of the last run of
// the page, and a page holds at most ingestsvc.MaxPage runs whatever the limit says.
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
	fp := lq.fingerprint()
	if lq.cursor != "" {
		cur, status := decodeCursor(lq.cursor, runCursorGeneration, fp)
		before, err := strconv.ParseInt(cur.ID, 10, 64)
		if status != cursorOK || err != nil || before < 1 {
			c.fail("invalid_input.cursor_invalid", nil)
			return
		}
		f.Before = before
	}
	sees := c.newSight()
	kept, next, ok := c.runsSeen(svc, sees, f, fp)
	if !ok {
		return
	}
	items := make([]map[string]any, 0, len(kept))
	for _, r := range kept {
		items = append(items, runView(sees.shown(r)))
	}
	c.ok(items, map[string]any{"result_complete": map[string]any{"returned": len(items), "truncated": false, "reason": nil, "next_cursor": next}})
}

// runsSeen reads the page of runs the caller may read. The runs a caller reads are those of the sources and the KGs its grants cover (REQ-1232). The service
// pages by run number, so a page the scope leaves short is filled from the next ones (up to maxRunPages of them), and the cursor goes on from the last run the
// page holds.
func (c *call) runsSeen(svc IngestService, sees *sight, f ingestsvc.Filter, fp string) ([]ingestsvc.Run, any, bool) {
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
		if len(kept) > f.Limit {
			kept = kept[:f.Limit]
			return kept, cursor(kept[len(kept)-1].ID), true
		}
		if page.Next <= 0 {
			return kept, nil, true
		}
		if len(kept) == f.Limit || pages+1 >= maxRunPages {
			return kept, cursor(page.Next), true
		}
		f.Before = page.Next
	}
}

// runFilter turns the filters of a list of runs into the filter of the service. A value that is no source id and no stage can match no run,
// and is refused as a value of the parameter.
func (c *call) runFilter(lq *listQuery) (ingestsvc.Filter, bool) {
	f := ingestsvc.Filter{Limit: min(lq.limit, ingestsvc.MaxPage)}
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
func sourceList(sources []ingestsvc.SourceInfo) *listDef {
	d := &listDef{
		filters:   map[string][]string{"adapter": opsEqIn},
		sorts:     []string{"name"},
		outFields: []string{"adapter", "breaker_open_until", "collector", "connection", "datasets", "disabled", "id", "last_run", "name", "revision", "windows"},
	}
	for _, s := range sources {
		d.rows = append(d.rows, row{id: s.ID, out: sourceView(s), vals: map[string]any{"adapter": s.Adapter, "name": s.Name}})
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
	c.serveList(sourceList(kept), "sources", "", nil)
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
	c.ok(sourceView(source), map[string]any{"allowed_actions": []allowedAction{c.ingestAction("start", "source", id, true)}})
}
