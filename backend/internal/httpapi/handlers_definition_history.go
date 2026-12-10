package httpapi

import (
	"sort"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The history of an item of the definitions, of any kind (ADR-0222, REQ-1276): its revisions, one revision with its document and the difference of two.

// itemHistory reads the revisions of an item: the changes service is the one that holds them, for every kind.
func (c *call) itemHistory() (*DefinitionChanges, string, []definitions.Revision, int64, bool) {
	ch, ok := c.changes()
	if !ok {
		return nil, "", nil, 0, false
	}
	id := c.r.PathValue("item_id")
	revs, err := ch.Svc.ItemHistory(c.r.Context(), id)
	if err != nil {
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			c.notFound("definition-item", id)
			return nil, "", nil, 0, false
		}
		c.changesFailed(err)
		return nil, "", nil, 0, false
	}
	var current int64
	if cur, found, err := c.headRevision(ch, id); err == nil && found {
		current = cur.RevNo
	}
	return ch, id, revs, current, true
}

func revisionView(r definitions.Revision, current int64, withBody bool) map[string]any {
	out := map[string]any{"item_id": r.ItemID, "revision": r.RevNo, "etag": ItemETag(r.RevNo), "content_hash": r.ContentHash, "schema_version": r.SchemaVersion,
		"created_by": r.CreatedBy, "created_at": r.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"), "message": textOrNil(r.Message), "current": r.RevNo == current}
	if withBody {
		out["document"] = rawOrEmpty(r.Body)
	}
	return out
}

// listItemRevisions serves GET /v1/definition-items/{item_id}/revisions: the revisions an item had, the newest first, of any kind.
func (c *call) listItemRevisions() {
	_, _, revs, current, ok := c.itemHistory()
	if !ok {
		return
	}
	d := &listDef{filters: map[string][]string{"created_by": opsEqIn, "current": opsEq}, sorts: []string{"revision", "created_at"}, defSort: []string{"-revision"},
		outFields: []string{"content_hash", "created_at", "created_by", "current", "etag", "item_id", "message", "revision", "schema_version"}}
	for _, r := range revs {
		d.rows = append(d.rows, row{id: strconv.FormatInt(r.RevNo, 10), vals: map[string]any{"revision": int(r.RevNo), "created_by": r.CreatedBy, "created_at": stamp(r.CreatedAt), "current": strconv.FormatBool(r.RevNo == current)}, out: revisionView(r, current, false)})
	}
	c.serveList(d, "", "", map[string]any{"current_revision": current})
}

func pickRevision(revs []definitions.Revision, no int64) (definitions.Revision, bool) {
	for _, r := range revs {
		if r.RevNo == no {
			return r, true
		}
	}
	return definitions.Revision{}, false
}

// getItemRevision serves GET /v1/definition-items/{item_id}/revisions/{revision}: one revision with its document.
func (c *call) getItemRevision() {
	_, id, revs, current, ok := c.itemHistory()
	if !ok {
		return
	}
	no, err := strconv.ParseInt(c.r.PathValue("revision"), 10, 64)
	r, found := pickRevision(revs, no)
	if err != nil || !found {
		c.notFound("definition-item-revision", id+"/"+c.r.PathValue("revision"))
		return
	}
	c.w.Header().Set("ETag", ItemETag(r.RevNo))
	c.ok(revisionView(r, current, true), nil)
}

// diffItemRevisions serves GET /v1/definition-items/{item_id}/diff?from=&to=: what differs between two revisions, by the pointer of each value; to is the
// revision the head holds when it is left out.
func (c *call) diffItemRevisions() {
	_, id, revs, current, ok := c.itemHistory()
	if !ok {
		return
	}
	q := c.r.URL.Query()
	number := func(name string, fallback int64) (int64, bool) {
		text := q.Get(name)
		if text == "" {
			return fallback, fallback > 0
		}
		n, err := strconv.ParseInt(text, 10, 64)
		return n, err == nil && n > 0
	}
	if q.Get("from") == "" {
		c.fail("invalid_input.field", map[string]any{"message": "from is the revision to start from"}, fieldError{Pointer: "/from", Code: "invalid_input.field_required", Params: map[string]any{}})
		return
	}
	from, okFrom := number("from", 0)
	to, okTo := number("to", current)
	if !okFrom || !okTo {
		c.fail("invalid_input.field", map[string]any{"message": "from and to are revision numbers"})
		return
	}
	a, foundA := pickRevision(revs, from)
	b, foundB := pickRevision(revs, to)
	if !foundA || !foundB {
		missing := from
		if foundA {
			missing = to
		}
		c.notFound("definition-item-revision", id+"/"+strconv.FormatInt(missing, 10))
		return
	}
	diff, err := diffBodies(a.Body, b.Body)
	if err != nil {
		c.changesFailed(err)
		return
	}
	changes := make([]map[string]any, 0, len(diff))
	for _, d := range diff {
		changes = append(changes, map[string]any{"pointer": d.Pointer, "op": d.Op, "before": d.Before, "after": d.After})
	}
	sort.SliceStable(changes, func(i, j int) bool { return changes[i]["pointer"].(string) < changes[j]["pointer"].(string) })
	c.ok(map[string]any{"item_id": id, "from": revisionView(a, current, false), "to": revisionView(b, current, false), "same": len(changes) == 0, "changes": changes}, nil)
}
