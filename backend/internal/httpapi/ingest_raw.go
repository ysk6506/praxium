package httpapi

import (
	"context"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The raw records of a dataset and the list of what is masked in them (ADR-0256): GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/raw-records and
// .../field-masks. A raw record holds the values of the source as it was received, before the mapping and its rules, so the route asks what the other routes
// that show such values ask (access-control.md 7-6): the ability inspect_sources for the source, and a whole read of the KG, because a record is of no type
// and a caller who reads some of the objects only could not be shown which of the records are theirs. Then each value is judged by its column: the sensitivity
// the declaration gives the column against the highest the caller reads, the names that say a secret, and the columns no declaration judged. Every read is a
// line of the audit log, read_raw_data, with the numbers and never a value.

// IngestRawRecords is the read of the raw records a service of the runs gives, each cell judged for the level of the reader; *ingestsvc.Service is it.
type IngestRawRecords interface {
	RawView(ctx context.Context, kg, source string, q ingestsvc.RawRecordQuery, level model.Sensitivity) (ingestsvc.RawView, error)
}

var _ IngestRawRecords = (*ingestsvc.Service)(nil)

// rawListDef is what the list of the raw records may be cut by.
var rawListDef = &listDef{outFields: []string{"content", "declaration", "fate", "fields", "key"}}

// rawCursorGeneration is the generation of the cursor of the list: a place in the order of the keys, with no state that goes stale.
const rawCursorGeneration = "raw-records"

func (c *call) rawReader() (IngestRawRecords, bool) {
	svc, ok := c.ingestService()
	if !ok {
		return nil, false
	}
	reader, ok := svc.(IngestRawRecords)
	if !ok {
		c.featureOff(featureIngest)
		return nil, false
	}
	return reader, true
}

// rawSeen says whether the caller reads the raw records of the source in the KG, and the highest sensitivity it reads, and answers when it does not. A source or a
// KG it has no grant in is not found; a caller without the ability inspect_sources is refused as the role it lacks; a caller whose grants reach some of the
// objects of the KG only is refused with permission.not_in_scope (no_whole_read).
func (c *call) rawSeen(kg, source string) (model.Sensitivity, bool) {
	sees := c.newSight()
	k := sees.kg(kg)
	if !sees.source(source) || !k.in {
		c.notFound("source", source)
		return "", false
	}
	if !sees.inspect(source) {
		c.failRole(access.AbilityInspectSources, "read the raw records of a source", nil)
		return "", false
	}
	if k.filter == nil || !k.filter.Exact() {
		c.fail("permission.not_in_scope", map[string]any{"reason": "no_whole_read", "kg": kg})
		return "", false
	}
	return k.filter.Floor(), true
}

// rawField is one value of a record as the caller may read it.
func rawField(name string, masked bool, reason, value string) map[string]any {
	f := map[string]any{"name": name, "masked": masked, "value": nil, "reason": nil}
	if masked {
		f["reason"] = reason
	} else {
		f["value"] = value
	}
	return f
}

// rawItem is a record as the service judged it for the caller.
func rawItem(r ingestsvc.RawRow) map[string]any {
	item := map[string]any{"key": r.Key, "fate": r.Fate, "declaration": "current", "content": "present"}
	if r.Earlier {
		item["declaration"] = "earlier"
	}
	if r.Removed {
		item["content"] = "removed"
	}
	fields := make([]map[string]any, 0, len(r.Fields))
	for _, f := range r.Fields {
		fields = append(fields, rawField(f.Name, f.Masked, f.Reason, f.Value))
	}
	item["fields"] = fields
	return item
}

// rawQuery is the query of the store a list query stands for and the fingerprint its cursor is bound to; a cursor that is not this list's is answered.
func (c *call) rawQuery(lq *listQuery, kg, source, dataset string) (ingestsvc.RawRecordQuery, string, bool) {
	fp := fingerprint(kg, source, dataset, lq.fingerprint())
	q := ingestsvc.RawRecordQuery{Dataset: dataset, Limit: min(lq.limit, ingestsvc.MaxRawPage), Count: lq.cursor == "" || lq.total}
	if lq.cursor != "" {
		cur, status := decodeCursor(lq.cursor, rawCursorGeneration, fp)
		if status != cursorOK || len(cur.Keys) != 1 {
			c.fail("invalid_input.cursor_invalid", nil)
			return q, fp, false
		}
		q.After, q.HasAfter = cur.Keys[0], true
	}
	return q, fp, true
}

// rawItems are the records of the page as the route shows them and the number of columns that are masked.
func rawItems(view ingestsvc.RawView) ([]map[string]any, int) {
	items := make([]map[string]any, 0, len(view.Rows))
	for _, r := range view.Rows {
		items = append(items, rawItem(r))
	}
	hidden := 0
	for _, m := range view.Masks {
		if m.Reason != "" {
			hidden++
		}
	}
	return items, hidden
}

// listRawRecords serves GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/raw-records.
func (c *call) listRawRecords() {
	c.noStore()
	reader, ok := c.rawReader()
	if !ok {
		return
	}
	lq, fail := parseListQuery(c.r.URL.Query(), rawListDef)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	kg, source, dataset := c.r.PathValue("kg"), c.r.PathValue("source_id"), c.r.PathValue("dataset_id")
	level, ok := c.rawSeen(kg, source)
	if !ok {
		return
	}
	q, fp, ok := c.rawQuery(lq, kg, source, dataset)
	if !ok {
		return
	}
	view, err := reader.RawView(c.r.Context(), kg, source, q, level)
	if err != nil {
		c.ingestError(err, ingestRef{kg: kg, source: source})
		return
	}
	items, hidden := rawItems(view)
	c.audit("read_raw_data", "kg", kg, "source", source, "dataset", dataset, "returned", len(items), "masked_columns", hidden)
	var next, total any
	if view.HasNext {
		next = encodeCursor(cursorBody{Gen: rawCursorGeneration, Query: fp, Keys: []string{view.Next}, ID: "raw"})
	}
	if q.Count {
		total = int(view.Total)
	}
	meta := c.kgRef(kg).Fields()
	meta["result_complete"] = c.pagedComplete(total, len(items), next, false, nil)
	c.ok(projectItems(items, lq.fields), meta)
}

// maskView is one column in the list of what is masked.
func maskView(m ingestsvc.RawMask) map[string]any {
	v := map[string]any{"name": m.Name, "position": m.Position, "sensitivity": textOrNil(m.Sensitivity), "masked": m.Reason != "", "reason": nil}
	if m.Reason != "" {
		v["reason"] = m.Reason
	}
	return v
}

// listFieldMasks serves GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/field-masks: for each column of the dataset whether the caller reads its
// values in the raw records and, when it does not, why. It holds names and words only, so it asks the source and the KG to be the caller's, not the right to
// inspect the source: a person who may not read the values may still know which are left out.
func (c *call) listFieldMasks() {
	c.noStore()
	reader, ok := c.rawReader()
	if !ok {
		return
	}
	kg, source, dataset := c.r.PathValue("kg"), c.r.PathValue("source_id"), c.r.PathValue("dataset_id")
	sees := c.newSight()
	k := sees.kg(kg)
	if !sees.source(source) || !k.in {
		c.notFound("source", source)
		return
	}
	level := model.SensitivityOpen
	if k.filter != nil && k.filter.Exact() && sees.inspect(source) {
		level = k.filter.Floor()
	}
	view, err := reader.RawView(c.r.Context(), kg, source, ingestsvc.RawRecordQuery{Dataset: dataset, Limit: 1}, level)
	if err != nil {
		c.ingestError(err, ingestRef{kg: kg, source: source})
		return
	}
	d := &listDef{filters: map[string][]string{"masked": opsEqIn, "reason": opsEqIn, "sensitivity": opsEqIn}, sorts: []string{"name", "position"}, defSort: []string{"position"}}
	for _, m := range view.Masks {
		v := maskView(m)
		d.rows = append(d.rows, row{id: m.Name, out: v, vals: map[string]any{"masked": strconv.FormatBool(v["masked"].(bool)), "reason": textOf(v["reason"]), "sensitivity": textOf(v["sensitivity"])}})
	}
	c.serveList(finishFields(d, "masked", "name", "position", "reason", "sensitivity"), "field-masks."+kg+"."+source+"."+dataset, "", c.kgRef(kg).Fields())
}

func textOf(v any) string {
	s, _ := v.(string)
	return s
}

// noStore marks the answer as one no cache may keep, the shared and the private alike (ADR-0256): the records a source received are the data of a source as the
// source holds it, and what a caller may read of them depends on the grants it holds now. It is the one exception to the rule that a list read by GET has an
// entity tag (ADR-0253 decision 6): such an answer has no tag and no 304, as a tag would only help a cache to keep it. It is set first, so that a refusal is not kept either.
func (c *call) noStore() {
	c.unstored = true
	c.w.Header().Set("Cache-Control", "no-store")
}

// storable says whether the answer may have a tag: false once noStore is set.
func (c *call) storable() bool { return !c.unstored }
