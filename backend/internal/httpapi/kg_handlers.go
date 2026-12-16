package httpapi

import (
	"encoding/json"
	"net/url"
	"sort"
	"strings"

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
		"kg_id": kg.ID.String(), "name": kg.Name, "alias": alias, "role": string(kg.Role), "state": string(kg.State),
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
		outFields: []string{"kg_id", "name", "alias", "role", "state", "definition_set", "generation", "projection_state", "created_at", "head_change_seq", "readable_through", "history_floor", "history_floor_at"}}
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

// splitFilters takes the filter[..][..] keys out of a query; the rest goes to the list parser.
func splitFilters(q url.Values) (rest url.Values, filters map[string][]string) {
	rest, filters = url.Values{}, map[string][]string{}
	for key, values := range q {
		if strings.HasPrefix(key, "filter[") {
			filters[key] = values
		} else {
			rest[key] = values
		}
	}
	return rest, filters
}

// findInput reads the filters of GET /objects into the input of find.
func findInput(filters map[string][]string, in *query.FindInput) *queryFailure {
	keys := make([]string, 0, len(filters))
	for key := range filters {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		field, op, ok := filterKey(key)
		if !ok {
			return bad("invalid_input.param_unknown", "param", key)
		}
		for _, value := range filters[key] {
			if fail := addFilter(in, field, op, value); fail != nil {
				return fail
			}
		}
	}
	return nil
}

func addFilter(in *query.FindInput, field, op, value string) *queryFailure {
	special := map[string]*string{"object_type": &in.ObjectType, "trait": &in.Trait, "text": &in.Text, "scope_id": &in.ScopeID}
	if dst, ok := special[field]; ok {
		if op != "equals" {
			return bad("invalid_input.filter_op_unknown", "field", field, "op", op, "allowed", []string{"equals"})
		}
		*dst = value
		return nil
	}
	if field == "identifier" {
		scheme, id, found := strings.Cut(value, ":")
		if op != "equals" || !found {
			return bad("invalid_input.filter_op_unknown", "field", field, "op", op, "allowed", []string{"equals"})
		}
		in.Identifier = &query.IdentifierFilter{Scheme: scheme, Value: id}
		return nil
	}
	f := query.AttrFilter{Name: field, Op: op, Values: []string{value}}
	switch op {
	case query.OpIn:
		f.Values = splitList(value)
	case query.OpRange:
		from, to, ok := strings.Cut(value, "..")
		if !ok {
			return bad("invalid_input.param_invalid", "param", "filter["+field+"][range]", "expected", "from..to")
		}
		f.Values = []string{from, to}
	}
	in.Attributes = append(in.Attributes, f)
	return nil
}

// objectsFind serves GET /v1/kgs/{kg}/objects: find in its short form.
func (c *call) objectsFind() {
	if !c.graphReady() {
		return
	}
	rest, filters := splitFilters(c.r.URL.Query())
	lq, fail := parseListQuery(rest, &listDef{freeSort: true, freeFields: true}, append([]string{"include_subtypes", "counts_by_type"}, kgParams...)...)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	common, ok := commonOf(c, lq)
	if !ok {
		return
	}
	in := query.FindInput{Common: common, Sort: queryKeys(lq.sort), Fields: lq.fields}
	if v := lq.others["include_subtypes"]; v != "" {
		flag := v == "true"
		if v != "true" && v != "false" {
			c.fail("invalid_input.param_invalid", map[string]any{"param": "include_subtypes", "expected": "true or false"})
			return
		}
		in.IncludeSubtypes = &flag
	}
	if v := lq.others["counts_by_type"]; v != "" {
		if v != "true" && v != "false" {
			c.fail("invalid_input.param_invalid", map[string]any{"param": "counts_by_type", "expected": "true or false"})
			return
		}
		in.CountsByType = v == "true"
	}
	if fail := findInput(filters, &in); fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	c.runFind(in)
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

// runFind asks find and writes the answer; the GET and the POST form share it.
func (c *call) runFind(in query.FindInput) {
	ans, p := c.v().read.Find(c.r.Context(), c.request(), in)
	answerRead(c, "find", ans, p)
}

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
	c.runNeighborsFields(in, lq.fields)
}

// runNeighbors asks neighbors and writes the answer; the GET and the POST form share it.
func (c *call) runNeighbors(in query.NeighborsInput) { c.runNeighborsFields(in, nil) }

// runNeighborsFields is runNeighbors for a request that selects the fields of the items it wants.
func (c *call) runNeighborsFields(in query.NeighborsInput, fields []string) {
	ans, p := c.v().read.Neighbors(c.r.Context(), c.request(), in)
	if p != nil || len(fields) == 0 {
		answerRead(c, "neighbors", ans, p)
		return
	}
	answerRead(c, "neighbors", kgread.Result[any]{Data: selectItems(ans.Data, fields), Meta: ans.Meta, Reads: ans.Reads, Count: ans.Count}, nil)
}

// selectItems is the data of an answer with only the fields asked for in each of its items.
func selectItems(data query.NeighborsData, fields []string) map[string]any {
	items := make([]map[string]any, 0, len(data.Items))
	for _, it := range data.Items {
		raw, _ := json.Marshal(it)
		var full map[string]any
		_ = json.Unmarshal(raw, &full)
		items = append(items, project(full, fields))
	}
	out := map[string]any{"object": data.Object, "groups": data.Groups}
	if len(items) > 0 {
		out["items"] = items
	}
	return out
}
