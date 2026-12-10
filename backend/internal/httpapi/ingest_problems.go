package httpapi

import (
	"context"
	"slices"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// The record problems of a source of a KG (ADR-0148 decision 10, ADR-0154): GET /v1/kgs/{kg}/sources/{source_id}/record-problems. A
// problem holds values of the source (the key, the words of the reason), so the route is of the KG and asks the role that reads it, as the
// routes of the objects do (read), with the same check. The service of the runs reads them; a server started without -source-ingestion
// answers server.ingest_disabled, as the routes of the runs do.

// IngestProblems is the read of the record problems a service of the runs gives; *ingestsvc.Service is it. A service of the runs that is
// not one answers the route as a server without the service.
type IngestProblems interface {
	RecordProblems(ctx context.Context, kg, source string, q ingestsvc.ProblemQuery) (ingestsvc.ProblemPage, error)
}

var _ IngestProblems = (*ingestsvc.Service)(nil)

// problemListDef is what the list of the record problems may be filtered by: the kind. It has no sort and no fields: the problems come in
// the order of the dataset, the key, the field, the kind and the reason, whole.
var problemListDef = &listDef{filters: map[string][]string{"kind": opsEqIn}}

// problemCursorGeneration is the generation the cursor of the list is issued at. The list has no state that makes a cursor stale: the cursor
// is a place in the order (the dataset, the key, the field and the kind of the last problem of the page, and how many problems of those four
// the pages gave; not the reason, which holds values of the source and may be as long as a cell), so a page after a run changed the
// problems goes on from its place without an error, and the pages are not one moment's list.
const problemCursorGeneration = "record-problems"

// listRecordProblems serves GET /v1/kgs/{kg}/sources/{source_id}/record-problems: a page of the problems the records of the source have now,
// in their order. The first page (no cursor) counts them all (result_complete.total); a page after it does not (null), so that reading
// every page does not count every problem again for each.
func (c *call) listRecordProblems() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	reader, ok := svc.(IngestProblems)
	if !ok {
		c.fail("server.ingest_disabled", nil)
		return
	}
	lq, fail := parseListQuery(c.r.URL.Query(), problemListDef)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	kg, source := c.r.PathValue("kg"), c.r.PathValue("source_id")
	if !c.problemsSeen(kg, source) {
		return
	}
	q := ingestsvc.ProblemQuery{Limit: min(lq.limit, ingestsvc.MaxProblemPage), Count: lq.cursor == ""}
	if q.Kinds, ok = c.problemKinds(lq); !ok {
		return
	}
	fp := fingerprint(kg, source, lq.fingerprint())
	if lq.cursor != "" {
		if q.After, ok = c.problemPlace(lq.cursor, fp); !ok {
			return
		}
	}
	page, err := reader.RecordProblems(c.r.Context(), kg, source, q)
	if err != nil {
		c.ingestError(err, ingestRef{kg: kg, source: source})
		return
	}
	c.ok(problemItems(page.Problems), map[string]any{"result_complete": problemComplete(page, fp, q.Count)})
}

// problemsSeen says whether the caller may read the problems of the source in the KG and answers when it may not. The problems hold values of the source (the
// key, the words of the reason), which are of no type: the caller has to read the source and the whole of the KG, as the sample of a source asks the reading of
// the types it fills (access-control.md 7-6, ADR-0213). A source or a KG it has no grant in is not found.
func (c *call) problemsSeen(kg, source string) bool {
	sees := c.newSight()
	k := sees.kg(kg)
	if !sees.source(source) || !k.in {
		c.notFound("source", source)
		return false
	}
	if k.filter == nil || !k.filter.Exact() {
		c.fail("permission.not_in_scope", map[string]any{"reason": "no_whole_read", "kg": kg})
		return false
	}
	return true
}

// problemPlace is the place a cursor of the problems goes on from; a cursor that is not one of this list is refused.
func (c *call) problemPlace(cursor, fp string) (*ingestsvc.ProblemPlace, bool) {
	cur, status := decodeCursor(cursor, problemCursorGeneration, fp)
	given, err := strconv.Atoi(cur.ID)
	if status != cursorOK || len(cur.Keys) != 4 || err != nil || given < 1 {
		c.fail("invalid_input.cursor_invalid", nil)
		return nil, false
	}
	return &ingestsvc.ProblemPlace{Dataset: cur.Keys[0], Key: cur.Keys[1], Field: cur.Keys[2], Kind: cur.Keys[3], Given: given}, true
}

// problemKinds is the kinds the filter names, sorted and each once: a kind that is none of the closed list is refused as a value of the
// parameter.
func (c *call) problemKinds(lq *listQuery) ([]string, bool) {
	var kinds []string
	for _, cond := range lq.filters {
		if len(cond.values) == 0 || (cond.op == "equals" && len(cond.values) != 1) {
			c.fail("invalid_input.param_invalid", map[string]any{"param": "filter[kind][" + cond.op + "]"})
			return nil, false
		}
		for _, v := range cond.values {
			if !slices.Contains(ingestsvc.ProblemKinds(), v) {
				c.fail("invalid_input.param_invalid", map[string]any{"param": "filter[kind][" + cond.op + "]"})
				return nil, false
			}
			kinds = append(kinds, v)
		}
	}
	slices.Sort(kinds)
	return slices.Compact(kinds), true
}

// problemItems is the problems as the contract says them: the key with its parts joined with |.
func problemItems(list []ingestsvc.RecordProblem) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, p := range list {
		out = append(out, map[string]any{"kind": p.Kind, "dataset": p.Dataset, "key": ingestsvc.KeyText(p.Key), "field": p.Field, "reason": p.Reason})
	}
	return out
}

// problemComplete is the result_complete of a page: how many it holds, the total on the first page, and the cursor of the next page when
// problems follow (the place the page ends at).
func problemComplete(page ingestsvc.ProblemPage, fp string, counted bool) map[string]any {
	var next, total any
	if at := page.Next; at != nil {
		next = encodeCursor(cursorBody{Gen: problemCursorGeneration, Query: fp, Keys: []string{at.Dataset, at.Key, at.Field, at.Kind}, ID: strconv.Itoa(at.Given)})
	}
	if counted {
		total = page.Total
	}
	return map[string]any{"total": total, "returned": len(page.Problems), "truncated": false, "reason": nil, "next_cursor": next}
}
