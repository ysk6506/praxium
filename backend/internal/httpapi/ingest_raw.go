package httpapi

import (
	"context"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The raw records of a dataset and the list of what is masked in them (ADR-0256): GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/raw-records and
// .../field-masks. A raw record holds the values of the source as it was received, before the mapping and its rules, so the route asks what the other routes
// that show such values ask (access-control.md 7-6): the ability inspect_sources for the source, and a whole read of the KG, because a record is of no type
// and a caller who reads some of the objects only could not be shown which of the records are theirs. Then each value is judged by its column: the sensitivity
// the declaration gives the column against the highest the caller reads, the names that say a secret, and the columns no declaration judged. Every read is a
// line of the audit log, read_raw_data, with the numbers and never a value.

// IngestRawRecords is the read of the raw records a service of the runs gives; *ingestsvc.Service is it.
type IngestRawRecords interface {
	RawRecords(ctx context.Context, kg, source string, q ingestsvc.RawRecordQuery) (ingestsvc.RawRecords, error)
}

var _ IngestRawRecords = (*ingestsvc.Service)(nil)

// The reasons a value is not shown that are not the column's: the content of the record was taken out (REQ-238).
const maskRedacted = "redacted_at_intake"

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

// rawItem is a record as the caller may read it: the cells of the current declaration named by its columns and judged one by one. A record of an earlier
// declaration has no names for its cells and shows none; one whose content was taken out shows its columns as masked.
func rawItem(ds ingest.Dataset, masks []string, r ingest.StoredRaw) map[string]any {
	item := map[string]any{"key": ingestsvc.KeyText(r.Key), "fate": r.Fate, "declaration": "current", "content": "present", "fields": []map[string]any{}}
	fields := make([]map[string]any, 0, len(ds.Columns))
	switch {
	case r.Cells == nil:
		item["content"] = "removed"
		for _, col := range ds.Columns {
			fields = append(fields, rawField(col.Name, true, maskRedacted, ""))
		}
	case !r.Current || len(r.Cells) != len(ds.Columns):
		item["declaration"] = "earlier"
	default:
		for i, col := range ds.Columns {
			fields = append(fields, rawField(col.Name, masks[i] != "", masks[i], r.Cells[i]))
		}
	}
	item["fields"] = fields
	return item
}

// columnMasks is why each column of the dataset is left out for a reader of the level, "" for one that is shown.
func columnMasks(ds ingest.Dataset, level model.Sensitivity) []string {
	out := make([]string, len(ds.Columns))
	for i, col := range ds.Columns {
		out[i] = ds.ColumnMask(col.Name, level)
	}
	return out
}

// listRawRecords serves GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/raw-records.
func (c *call) listRawRecords() {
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
	fp := fingerprint(kg, source, dataset, lq.fingerprint())
	q := ingestsvc.RawRecordQuery{Dataset: dataset, Limit: min(lq.limit, ingestsvc.MaxRawPage), Count: lq.cursor == "" || lq.total}
	if lq.cursor != "" {
		cur, status := decodeCursor(lq.cursor, rawCursorGeneration, fp)
		if status != cursorOK || len(cur.Keys) != 1 {
			c.fail("invalid_input.cursor_invalid", nil)
			return
		}
		q.After, q.HasAfter = cur.Keys[0], true
	}
	page, err := reader.RawRecords(c.r.Context(), kg, source, q)
	if err != nil {
		c.ingestError(err, ingestRef{kg: kg, source: source})
		return
	}
	masks := columnMasks(page.Dataset, level)
	items := make([]map[string]any, 0, len(page.Records))
	hidden := 0
	for _, r := range page.Records {
		items = append(items, rawItem(page.Dataset, masks, r))
	}
	for _, m := range masks {
		if m != "" {
			hidden++
		}
	}
	c.audit("read_raw_data", "kg", kg, "source", source, "dataset", dataset, "returned", len(items), "masked_columns", hidden)
	var next, total any
	if page.HasNext {
		next = encodeCursor(cursorBody{Gen: rawCursorGeneration, Query: fp, Keys: []string{page.Next}, ID: "raw"})
	}
	if q.Count {
		total = int(page.Total)
	}
	meta := c.kgRef(kg).Fields()
	meta["result_complete"] = c.pagedComplete(total, len(items), next, false, nil)
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(projectItems(items, lq.fields), meta)
}

// maskView is one column in the list of what is masked.
func maskView(position int, col ingest.Column, reason string) map[string]any {
	sens := col.Sensitivity
	if sens == "" {
		sens = string(model.SensitivityOpen)
	}
	v := map[string]any{"name": col.Name, "position": position, "sensitivity": sens, "masked": reason != "", "reason": nil}
	if reason != "" {
		v["reason"] = reason
	}
	return v
}

// listFieldMasks serves GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/field-masks: for each column of the dataset whether the caller reads its
// values in the raw records and, when it does not, why. It holds names and words only, so it asks the source and the KG to be the caller's, not the right to
// inspect the source: a person who may not read the values may still know which are left out.
func (c *call) listFieldMasks() {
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
	page, err := reader.RawRecords(c.r.Context(), kg, source, ingestsvc.RawRecordQuery{Dataset: dataset, Limit: 1})
	if err != nil {
		c.ingestError(err, ingestRef{kg: kg, source: source})
		return
	}
	d := &listDef{filters: map[string][]string{"masked": opsEqIn, "reason": opsEqIn, "sensitivity": opsEqIn}, sorts: []string{"name", "position"}, defSort: []string{"position"}}
	for i, col := range page.Dataset.Columns {
		v := maskView(i+1, col, page.Dataset.ColumnMask(col.Name, level))
		d.rows = append(d.rows, row{id: col.Name, out: v, vals: map[string]any{"masked": strconv.FormatBool(v["masked"].(bool)), "reason": textOf(v["reason"]), "sensitivity": v["sensitivity"]}})
	}
	c.serveList(finishFields(d, "masked", "name", "position", "reason", "sensitivity"), "field-masks."+kg+"."+source+"."+dataset, "", c.kgRef(kg).Fields())
}

func textOf(v any) string {
	s, _ := v.(string)
	return s
}
