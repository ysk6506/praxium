package httpapi

import (
	"encoding/json"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// kgView is the JSON of one KG (rest-api-resources-graph.md 1-1). The change numbers of its head count every change of the KG, hidden ones too, so
// they are said to a caller that reads the KG whole alone (whole), as the event of a change without counts is (ADR-0213 decision 2, ADR-0217); a caller
// cut by type or by row has no head to be told.
func kgView(kg graph.KG, head graph.Head, whole bool) map[string]any {
	var alias any
	if kg.Role == graph.RoleProduction {
		alias = graph.MainAlias
	}
	view := map[string]any{
		"id": kg.ID.String(), "name": kg.Name, "alias": alias, "role": string(kg.Role), "state": string(kg.State),
		"definition_set": kg.DefinitionSetHash.String(), "generation": kg.Generation,
		"projection_state": "none", "created_at": kg.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
	}
	if whole {
		view["head_change_seq"], view["readable_through"] = head.AppliedSeq, head.ReadableThrough
	}
	return view
}

// kgList serves GET /v1/kgs: the KGs, ordered by id, in pages.
func (c *call) kgList() {
	if !c.graphReady() {
		return
	}
	def := &listDef{filters: map[string][]string{"role": {"equals", "in"}, "state": {"equals", "in"}}, sorts: []string{"name", "created_at"},
		outFields: []string{"id", "name", "alias", "role", "state", "definition_set", "generation", "projection_state", "created_at", "head_change_seq", "readable_through", "history_floor", "history_floor_at", "hash_key", "deletion"}}
	kgs, err := c.s.kgs.ListKGs(c.r.Context())
	if err != nil {
		c.failErr(err)
		return
	}
	// a KG the caller has no grant in is not in the list, as it is not found by its name (ADR-0213)
	sight, p := c.v().read.KGSight(c.r.Context(), c.subject)
	if p != nil {
		c.failProblem(p)
		return
	}
	sort.Slice(kgs, func(i, j int) bool { return kgs[i].ID.String() < kgs[j].ID.String() })
	for _, kg := range kgs {
		sees, whole := sight(kg)
		if !sees {
			continue
		}
		r, ok := c.kgRow(kg, whole)
		if !ok {
			return
		}
		def.rows = append(def.rows, r)
	}
	c.kgListOut(def, "kgs")
}

// kgListOut parses the query of a list read from the KG, cuts one page of def and writes it with its result_complete: the end the lists of the KG that are
// held in memory share. The answer is tagged by its digest, as every read of the KG is.
func (c *call) kgListOut(def *listDef, generation string) {
	lq, fail := parseListQuery(c.r.URL.Query(), def)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	pg, fail, cerr := def.run(lq, generation)
	switch {
	case pg.answered:
		return
	case fail != nil:
		c.fail(fail.code, fail.params)
		return
	case cerr == cursorStaleGeneration:
		c.fail("conflict.generation_changed", nil)
		return
	case cerr != cursorOK:
		c.fail("invalid_input.cursor_invalid", nil)
		return
	}
	items := pg.items
	if items == nil {
		items = []map[string]any{}
	}
	c.kgOK(items, map[string]any{"result_complete": c.pageComplete(pg.total, len(items), pg.next)})
}

// pageComplete is the result_complete of a page of a list held in memory: the count of the whole list, the page and the cursor of the next one.
func (c *call) pageComplete(total, returned int, next string) map[string]any {
	var cursor any
	if next != "" {
		cursor = next
	}
	total, relation := c.cappedTotal(total)
	return map[string]any{"total": total, "total_relation": relation, "returned": returned, "truncated": false, "reason": nil, "next_cursor": cursor, "has_more": next != ""}
}

// kgRow is the row of one KG of the list; its head is read for a caller that is told it (whole). false when the head cannot be read (the answer is made).
func (c *call) kgRow(kg graph.KG, whole bool) (row, bool) {
	var head graph.Head
	if whole {
		var err error
		if head, err = c.s.kgs.Head(c.r.Context(), kg.ID); err != nil {
			c.failErr(err)
			return row{}, false
		}
	}
	view := kgView(kg, head, whole)
	if !c.addHistory(view, kg, whole) {
		return row{}, false
	}
	c.addAdminViews(kg, view)
	return row{id: kg.ID.String(), vals: map[string]any{"role": string(kg.Role), "state": string(kg.State), "name": kg.Name, "created_at": kg.CreatedAt.UTC().Format("2006-01-02T15:04:05Z")}, out: view}, true
}

// addHistory puts into the view of a KG how far back its history can be read (ADR-0240): the oldest change number a past read may ask for, which counts the changes of the
// whole KG and so is told to a caller that reads it whole alone, and when that change was applied, which any caller that sees the KG is told. A store that does not delete
// its history (memory, file) says from the beginning: 0 and no time.
func (c *call) addHistory(view map[string]any, kg graph.KG, whole bool) bool {
	var b graph.HistoryBounds
	if src, ok := c.s.kgs.(graph.Bounds); ok {
		var err error
		if b, err = src.HistoryBounds(c.r.Context(), kg.ID); err != nil {
			c.failErr(err)
			return false
		}
	}
	var at any
	if !b.FloorAt.IsZero() {
		at = b.FloorAt.UTC().Format("2006-01-02T15:04:05Z")
	}
	view["history_floor_at"] = at
	if whole {
		view["history_floor"] = b.Floor
	}
	return true
}

// kgOne serves GET /v1/kgs/{kg}; {kg} is an id, a name or the alias main.
func (c *call) kgOne() {
	if !c.graphReady() {
		return
	}
	if _, bad := c.getQuery(nil); !bad {
		return
	}
	kg, err := c.s.kgs.GetKG(c.r.Context(), c.r.PathValue("kg"))
	if err != nil {
		c.failErr(err)
		return
	}
	if p := c.v().read.CheckKG(c.r.Context(), c.request()); p != nil {
		c.failProblem(p)
		return
	}
	view, ok := c.kgAnswer(kg)
	if !ok {
		return
	}
	c.kgOK(view, map[string]any{"allowed_actions": c.allowedActions("kg", kg.ID.String())})
}

// queryKeys are the keys of a sort as the reads take them.
func queryKeys(keys []sortKey) []query.SortKey {
	var out []query.SortKey
	for _, k := range keys {
		out = append(out, query.SortKey{Field: k.field, Desc: k.desc})
	}
	return out
}

// neighborFields are the fields of an item of neighbors that `fields` may select.
var neighborFields = []string{"link_id", "link_type", "meaning", "direction", "step", "via_object_id", "via_hidden", "peer_object_id", "peer_type", "peer_display_name", "grade", "basis"}

// objectGet serves GET /v1/kgs/{kg}/objects/{object_id}: get.
func (c *call) objectGet() {
	if !c.graphReady() {
		return
	}
	lq, fail := parseListQuery(c.r.URL.Query(), &listDef{}, append([]string{"include"}, kgParams...)...)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	common, ok := commonOf(c, lq)
	if !ok {
		return
	}
	c.runGet(query.GetInput{Common: common, ObjectID: c.r.PathValue("object_id"), Include: lq.include})
}

// runGet asks get and writes the answer; the GET and the POST form share it.
func (c *call) runGet(in query.GetInput) {
	ans, p := c.v().read.Get(c.r.Context(), c.request(), in)
	if p == nil {
		ans.Meta["allowed_actions"] = c.allowedActions("object", ans.Data.Object.ObjectID)
	}
	answerRead(c, "get", ans, p)
}

// objectLinks serves GET /v1/kgs/{kg}/objects/{object_id}/links: neighbors.
func (c *call) objectLinks() {
	if !c.graphReady() {
		return
	}
	def := &listDef{filters: map[string][]string{"link_type": {"in", "equals"}, "meaning": {"in", "equals"},
		"peer_type": {"in", "equals"}, "direction": {"equals"}}, sorts: query.NeighborSortFields(), outFields: neighborFields}
	lq, fail := parseListQuery(c.r.URL.Query(), def, append([]string{"max_steps"}, kgParams...)...)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	common, ok := commonOf(c, lq)
	if !ok {
		return
	}
	in := query.NeighborsInput{Common: common, ObjectID: c.r.PathValue("object_id"), Sort: queryKeys(lq.sort)}
	if steps, err := kgread.OptInt(lq.others["max_steps"]); err != nil {
		c.fail("invalid_input.param_invalid", map[string]any{"param": "max_steps"})
		return
	} else if steps != nil {
		in.MaxSteps = int(*steps)
	}
	for _, cond := range lq.filters {
		switch cond.field {
		case "link_type":
			in.LinkTypes = append(in.LinkTypes, cond.values...)
		case "meaning":
			in.Meanings = append(in.Meanings, cond.values...)
		case "peer_type":
			in.PeerTypes = append(in.PeerTypes, cond.values...)
		case "direction":
			in.Direction = cond.values[0]
		}
	}
	c.runNeighbors(in, lq.fields)
}

// runNeighbors asks neighbors and writes the answer as a list of links; fields, when the caller selected some, cuts each link to them.
func (c *call) runNeighbors(in query.NeighborsInput, fields []string) {
	ans, p := c.v().read.Neighbors(c.r.Context(), c.request(), in)
	var project func(rows any) any
	if len(fields) > 0 {
		project = func(rows any) any { return selectItems(rows, fields) }
	}
	answerReadAs(c, "neighbors", ans, p, project)
}

// selectItems is the links of an answer with only the fields asked for in each of them.
func selectItems(rows any, fields []string) []map[string]any {
	items, _ := rows.([]query.NeighborItem)
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		raw, _ := json.Marshal(it)
		var full map[string]any
		_ = json.Unmarshal(raw, &full)
		out = append(out, project(full, fields))
	}
	return out
}
