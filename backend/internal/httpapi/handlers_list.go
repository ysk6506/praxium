package httpapi

import "encoding/json"

// registryETag is the entity tag of an answer from the registry: the model's
// hash and the query, so the same URL keeps its tag until the model changes
// (rest-api.md 3-6).
func (c *call) registryETag() string {
	return quote(c.v().lists.generation + "." + fingerprint(c.r.URL.Path, c.r.URL.Query().Encode()))
}

// listHandler serves a list resource: filter, sort, fields and cursor in the
// closed grammar, the answer as data array and meta.page.
func listHandler(pick func(*registryLists) *listDef) func(*call) {
	return func(c *call) { listWith(c, pick(c.v().lists)) }
}

// listErrorCodes serves GET /v1/catalog/error-codes: the codes of the problems and of the checks of the definitions, which the server may hold more of than a build
// of the registry knows (the kinds of definition are the server's).
func (c *call) listErrorCodes() { listWith(c, errorCodeList(c.s.defKinds)) }

// listWith serves one list definition of the registry.
func listWith(c *call, def *listDef) {
	c.serveList(def, c.v().lists.generation, c.registryETag(), map[string]any{"model_hash": c.v().lists.generation})
}

// serveList filters, sorts and cuts one page of def and writes it. An empty etag means the answer is not cached
// (the lists of users and tokens). generation is what a cursor of this list must have been issued at.
func (c *call) serveList(def *listDef, generation, etag string, extra map[string]any, params ...string) {
	lq, fail := parseListQuery(c.r.URL.Query(), def, params...)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	pg, fail, cerr := def.run(lq, generation)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	if pg.answered {
		return
	}
	switch cerr {
	case cursorMalformed:
		c.fail("invalid_input.cursor_invalid", nil)
		return
	case cursorStaleGeneration:
		c.fail("conflict.generation_changed", nil)
		return
	}
	items := pg.items
	if items == nil {
		items = []map[string]any{}
	}
	var next any
	if pg.next != "" {
		next = pg.next
	}
	total, relation := c.cappedTotal(pg.total)
	meta := map[string]any{
		"result_complete": map[string]any{
			"total": total, "total_relation": relation, "returned": len(items), "truncated": false, "reason": nil, "next_cursor": next, "has_more": next != nil,
		},
	}
	if def.cut != "" {
		rc := meta["result_complete"].(map[string]any)
		rc["truncated"], rc["reason"] = true, def.cut
	}
	for k, v := range pg.meta {
		meta[k] = v
	}
	for k, v := range extra {
		meta[k] = v
	}
	hiddenMeta(meta)
	c.listOK(etag, items, meta)
}

// bodyETag asks serveList for the tag of the body: a list of the KG or of the changes has no model hash to tag it by, so its tag is the digest of what it
// answers, the way a read of the KG tags its answer (ADR-0223).
const bodyETag = "\x00body"

// listOK writes a list. etag is the tag of the answer, bodyETag for the digest of the answer, empty for none (the lists of users and tokens); a request that
// already holds the tag gets 304.
func (c *call) listOK(etag string, items any, meta map[string]any) {
	if etag == bodyETag {
		raw, _ := json.Marshal(map[string]any{"data": items, "meta": meta})
		etag = digestETag(raw)
	}
	if etag != "" && c.storable() && c.notModified(etag) {
		return
	}
	c.ok(items, meta)
}

// hiddenMeta writes meta.hidden, the one shape of what the caller's scope hid, from the some_hidden and hidden_count a route of the observation area keeps
// besides it (ADR-0223).
func hiddenMeta(meta map[string]any) {
	some, ok := meta["some_hidden"].(bool)
	if !ok {
		return
	}
	h := map[string]any{"has_hidden": some, "hidden_reached": some, "hidden_reached_count": nil}
	if n, ok := meta["hidden_count"]; ok {
		h["hidden_reached_count"] = n
	}
	meta["hidden"] = h
}

// getQuery reads the query of a single resource: only include, from a closed list.
func (c *call) getQuery(allowed []string) ([]string, bool) {
	var include []string
	for key, values := range c.r.URL.Query() {
		if key != "include" {
			c.fail("invalid_input.param_unknown", map[string]any{"param": key})
			return nil, false
		}
		include = splitList(values[len(values)-1])
	}
	for _, name := range include {
		if !contains(allowed, name) {
			c.fail("invalid_input.include_unknown", map[string]any{"include": name, "allowed": allowed})
			return nil, false
		}
	}
	return include, true
}

// one writes a single resource of the registry: ETag, Content-Location when
// the request used a name or an old name, allowed_actions.
func (c *call) one(kind, canonical, requested string, data map[string]any) {
	if c.notModified(c.registryETag()) {
		return
	}
	if canonical != requested {
		c.w.Header().Set("Content-Location", c.r.URL.Path[:len(c.r.URL.Path)-len(requested)]+canonical)
	}
	c.ok(data, map[string]any{
		"allowed_actions": c.allowedActions(kind, canonical),
		"model_hash":      c.v().lists.generation,
	})
}
