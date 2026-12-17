package httpapi

import (
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The timeline of a resource (REQ-185, data-observability.md 9.4). A source has one: an event for each of its runs, newest first, made of
// the record of the run alone. The list has no total; its cursor goes on from the last run of the page.

func timelineRoutes() []routeSpec {
	return []routeSpec{get("/v1/resources/{resource_kind}/{resource_id}/timeline", reader, (*call).resourceTimeline)}
}

// timelineListDef has no filter, no sort and no fields: the events come newest first, whole.
var timelineListDef = &listDef{}

// timelineCursorGeneration is the generation the cursor of a timeline is issued at: it goes on from a run number, which no state makes stale.
const timelineCursorGeneration = "timeline"

func (c *call) resourceTimeline() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	kind, id := c.r.PathValue("resource_kind"), c.r.PathValue("resource_id")
	if kind != ingestsvc.TimelineKindSource {
		c.notFound("resource_kind", kind)
		return
	}
	if !c.newSight().source(id) {
		c.notFound("source", id)
		return
	}
	f, want, fp, ok := c.timelineFilter(id)
	if !ok {
		return
	}
	page, err := svc.List(c.r.Context(), f)
	if err != nil {
		c.ingestError(err, ingestRef{source: id})
		return
	}
	if len(page.Runs) == 0 && f.Before == 0 {
		// a source with no run has a timeline only when the definitions have the source
		if _, err := svc.Source(c.r.Context(), id); err != nil {
			c.ingestError(err, ingestRef{source: id})
			return
		}
	}
	items, next := timelinePage(page, want, fp)
	c.listOK(bodyETag, items, map[string]any{"result_complete": c.pagedComplete(nil, len(items), next, false, nil)})
}

// timelinePage makes the events of the page and its cursor. One run more than the page is read, to know whether another page follows: a page that is full and has
// nothing after it gets no cursor (a page of the most the service gives cannot read the extra one, and gets the cursor the service gives).
func timelinePage(page ingestsvc.Page, want int, fp string) ([]map[string]any, any) {
	items := make([]map[string]any, 0, len(page.Runs))
	for _, r := range page.Runs {
		items = append(items, timelineView(ingestsvc.TimelineOf(r)))
	}
	cursor := func(run int64) any {
		return encodeCursor(cursorBody{Gen: timelineCursorGeneration, Query: fp, ID: strconv.FormatInt(run, 10)})
	}
	switch {
	case len(page.Runs) > want:
		return items[:want], cursor(page.Runs[want-1].ID)
	case want == ingestsvc.MaxPage && page.Next > 0 && len(page.Runs) == want:
		return items, cursor(page.Next)
	}
	return items, nil
}

// timelineFilter reads the query of a timeline into the filter of the runs it is made of, and the fingerprint its cursors are issued
// under. It answers the call itself when the query or the cursor is not right.
func (c *call) timelineFilter(id string) (ingestsvc.Filter, int, string, bool) {
	lq, fail := parseListQuery(c.r.URL.Query(), timelineListDef)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return ingestsvc.Filter{}, 0, "", false
	}
	want := min(lq.limit, ingestsvc.MaxPage)
	f := ingestsvc.Filter{Source: id, Limit: min(want+1, ingestsvc.MaxPage)}
	fp := lq.fingerprint() + "|" + id
	if lq.cursor != "" {
		cur, status := decodeCursor(lq.cursor, timelineCursorGeneration, fp)
		before, err := strconv.ParseInt(cur.ID, 10, 64)
		if status != cursorOK || err != nil || before < 1 {
			c.fail("invalid_input.cursor_invalid", nil)
			return ingestsvc.Filter{}, 0, "", false
		}
		f.Before = before
	}
	return f, want, fp, true
}

// timelineView is an event of a timeline as the contract says it.
func timelineView(e ingestsvc.TimelineEvent) map[string]any {
	var set any
	if e.DefinitionSet > 0 {
		set = "D-" + strconv.FormatInt(e.DefinitionSet, 10)
	}
	return map[string]any{"at": timeText(e.At), "resource_kind": e.ResourceKind, "resource_id": e.ResourceID, "event_kind": e.Kind, "severity": e.Severity,
		"ref": map[string]any{"kind": ingestsvc.TimelineRefKindSyncRun, "id": kernel.RunRef(e.RunID)}, "summary": e.Summary, "definition_set": set}
}
