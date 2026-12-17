package httpapi

import (
	"net/http"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// The candidates for duplicates (ADR-0242 decision 5): the list and the one of a KG, how far the scan is, and the rescan of a type. A candidate is seen by a caller who
// reads both of its objects; what the service judges, these routes only write.

// duplicateOperators are the roles that may ask the scan to look at a type again.
var duplicateOperators = []string{"admin", "operator"}

// duplicateCursorGeneration is the generation the cursors of the list of candidates are issued at.
const duplicateCursorGeneration = "duplicate-candidates"

var duplicateListDef = &listDef{
	filters: map[string][]string{"object_type": {"equals"}, "verdict": {"equals"}, "min_score": {"equals"}, "state": {"equals"}, "source_id": {"equals"}, "evidence": {"equals"},
		"object_id": {"equals"}},
	sorts:     []string{"score"},
	defSort:   []string{"-score"},
	outFields: []string{"candidate_id", "object_type", "verdict", "score", "state", "decision", "evidence", "source_ids", "objects", "first_seq", "last_seq", "apply_state", "problems"},
}

func duplicateRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/kgs/{kg}/duplicate-candidates", reader, (*call).listDuplicateCandidates),
		get("/v1/kgs/{kg}/duplicate-candidates/{candidate_id}", reader, (*call).getDuplicateCandidate),
		{method: http.MethodPost, path: "/v1/kgs/{kg}/duplicate-candidates/{candidate_id}:propose", roles: editors, handle: (*call).proposeDuplicateDecision,
			mux: "/v1/kgs/{kg}/duplicate-candidates/{candidate_action}"},
		get("/v1/kgs/{kg}/duplicate-scans", reader, (*call).getDuplicateScan),
		post("/v1/kgs/{kg}/duplicate-scans:rescan", duplicateOperators, (*call).rescanDuplicates),
	}
}

// listDuplicateCandidates serves GET /v1/kgs/{kg}/duplicate-candidates.
func (c *call) listDuplicateCandidates() {
	if !c.graphReady() {
		return
	}
	lq, in, ok := c.duplicateListQuery()
	if !ok {
		return
	}
	res, p := c.v().read.DuplicateList(c.r.Context(), c.request(), in)
	if p != nil {
		c.failProblem(p)
		return
	}
	items := make([]map[string]any, 0, len(res.Data.Items))
	for _, it := range res.Data.Items {
		items = append(items, project(c.v().read.DuplicateView(it, false), lq.fields))
	}
	var next any
	if n := res.Data.Next; n != nil {
		next = encodeCursor(cursorBody{Gen: duplicateCursorGeneration, Query: lq.fingerprint(), Keys: []string{strconv.FormatFloat(n.Score, 'g', -1, 64)}, ID: n.ID})
	}
	var reason any
	if res.Data.Truncated {
		reason = "scan_window"
	}
	complete := map[string]any{"total": res.Data.Total, "total_relation": res.Data.TotalRelation, "returned": len(items), "truncated": res.Data.Truncated, "reason": reason,
		"next_cursor": next, "has_more": next != nil}
	meta := res.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	meta["result_complete"] = complete
	c.readRecord("duplicate_candidates", res.Reads, res.Count)
	c.s.readLimits.Read(c.subject.ID, res.Count)
	c.kgOK(items, meta)
}

// duplicateListQuery reads the query of the list into what the service is asked; it answers the request itself and says false when the query is wrong.
func (c *call) duplicateListQuery() (*listQuery, kgread.DuplicateListInput, bool) {
	var in kgread.DuplicateListInput
	lq, fail := parseListQuery(c.r.URL.Query(), duplicateListDef)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return nil, in, false
	}
	for _, k := range lq.sort {
		if k.field != "score" || !k.desc {
			c.fail("invalid_input.sort_field_unknown", map[string]any{"field": k.field, "allowed": []string{"-score"}})
			return nil, in, false
		}
	}
	in = kgread.DuplicateListInput{Limit: lq.limit, TotalCap: c.s.totalCap}
	for _, cond := range lq.filters {
		if !c.duplicateFilter(&in, cond.field, cond.values[0]) {
			return nil, in, false
		}
	}
	if lq.cursor != "" {
		cur, status := decodeCursor(lq.cursor, duplicateCursorGeneration, lq.fingerprint())
		score, err := strconv.ParseFloat(firstOf(cur.Keys), 64)
		if status != cursorOK || err != nil {
			c.fail("invalid_input.cursor_invalid", nil)
			return nil, in, false
		}
		in.AfterID, in.AfterScore = cur.ID, &score
	}
	return lq, in, true
}

// duplicateFilter puts one filter of the list into the input of the service; a score that is not a number from 0 to 1 is refused.
func (c *call) duplicateFilter(in *kgread.DuplicateListInput, field, v string) bool {
	switch field {
	case "object_type":
		in.ObjectType = v
	case "verdict":
		in.Verdict = v
	case "state":
		in.State = v
	case "source_id":
		in.SourceID = v
	case "evidence":
		in.Evidence = v
	case "object_id":
		in.ObjectID = v
	case "min_score":
		n, err := strconv.ParseFloat(v, 64)
		if err != nil || n < 0 || n > 1 {
			c.fail("invalid_input.param_invalid", map[string]any{"param": "filter[min_score][equals]", "expected": "a number from 0 to 1"})
			return false
		}
		in.MinScore = n
	}
	return true
}

func firstOf(list []string) string {
	if len(list) == 0 {
		return ""
	}
	return list[0]
}

// getDuplicateCandidate serves GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}.
func (c *call) getDuplicateCandidate() {
	if !c.graphReady() {
		return
	}
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	res, p := c.v().read.DuplicateGet(c.r.Context(), c.request(), c.r.PathValue("candidate_id"))
	if p != nil {
		c.failProblem(p)
		return
	}
	c.readRecord("duplicate_candidate", res.Reads, res.Count)
	c.s.readLimits.Read(c.subject.ID, res.Count)
	c.kgOK(c.v().read.DuplicateView(res.Data, true), res.Meta)
}

// getDuplicateScan serves GET /v1/kgs/{kg}/duplicate-scans: how far the scan is. A caller whose reads are cut is told how far and when, not what the scan found.
func (c *call) getDuplicateScan() {
	if !c.graphReady() {
		return
	}
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	res, p := c.v().read.DuplicateScan(c.r.Context(), c.request())
	if p != nil {
		c.failProblem(p)
		return
	}
	d := res.Data
	out := map[string]any{"watermark_seq": d.Watermark, "behind": d.Behind, "passes": d.Passes, "last_pass_at": timeText(d.LastPass), "detail": d.Detail}
	if d.Detail {
		last := d.State.Last
		out["last_pass"] = map[string]any{"seen": last.Seen, "candidates": last.Candidates, "shared_value": last.Shared, "conflicts": last.Conflicts, "millis": last.Millis}
		out["shared_value"], out["conflicts"] = d.State.Shared, d.State.Conflicts
		out["candidate_cap_reached"] = nonNil(d.CapReached)
		rescans := make([]string, 0, len(d.State.Rescans))
		for t := range d.State.Rescans {
			rescans = append(rescans, t)
		}
		out["rescans"] = rescans
	}
	c.kgOK(out, res.Meta)
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

type rescanBody struct {
	ObjectType string `json:"object_type"`
}

// rescanDuplicates serves POST /v1/kgs/{kg}/duplicate-scans:rescan: the type is scanned again from its first object, by the worker, soon.
func (c *call) rescanDuplicates() {
	if !c.graphReady() {
		return
	}
	var body rescanBody
	if !c.readIdempotent(&body) {
		return
	}
	if p := c.v().read.DuplicateRescan(c.r.Context(), c.request(), body.ObjectType); p != nil {
		c.failProblem(p)
		return
	}
	c.audit("duplicate_rescan_asked", "kg", c.r.PathValue("kg"), "object_type", body.ObjectType)
	c.accepted(map[string]any{"object_type": body.ObjectType, "state": "asked"}, map[string]any{})
}
