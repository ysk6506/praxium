package httpapi

import (
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// The possible overlaps of a trial as a caller reads them (ADR-0242 decision 6). The trial keeps the overlaps it found without a name; the caller sees an overlap only when
// it inspects the source of the trial and reads the object of the KG it overlaps, with the name it reads now. The overlaps it may not see are counted in hidden_total and
// nothing else is said of them.

// overlapsShown is what a caller reads of the overlaps of a trial.
type overlapsShown struct {
	items     []any
	total     int
	truncated bool
	hidden    int
}

type storedOverlaps struct {
	Items     []map[string]any `json:"items"`
	Total     int              `json:"total"`
	Truncated bool             `json:"truncated"`
}

// storedOverlapsOf reads the document of a trial; a trial that has none (it is not over) has no overlaps.
func storedOverlapsOf(t TrialIngest) storedOverlaps {
	var st storedOverlaps
	if len(t.Overlaps) == 0 || json.Unmarshal(t.Overlaps, &st) != nil {
		return storedOverlaps{}
	}
	return st
}

// countOnly is the overlaps of a trial in a list: how many it found, and none of them (one trial is read for them).
func countOnly(t TrialIngest) overlapsShown {
	st := storedOverlapsOf(t)
	return overlapsShown{items: []any{}, total: st.Total, truncated: st.Truncated}
}

// trialOverlaps cuts the overlaps of a trial to what the caller reads.
func (c *call) trialOverlaps(t TrialIngest) overlapsShown {
	st := storedOverlapsOf(t)
	out := overlapsShown{items: []any{}, total: st.Total, truncated: st.Truncated}
	if len(st.Items) == 0 {
		return out
	}
	sight := c.newSight()
	if !sight.inspect(t.SourceID) {
		out.hidden = len(st.Items)
		return out
	}
	ids := make([]string, 0, len(st.Items))
	for _, it := range st.Items {
		if id, _ := it["existing_object_id"].(string); id != "" {
			ids = append(ids, id)
		}
	}
	names, p := c.v().read.ReadableObjects(c.r.Context(), kgread.Request{Subject: c.subject, Trace: c.trace, KG: t.KG}, ids)
	if p != nil {
		out.hidden = len(st.Items)
		return out
	}
	for _, it := range st.Items {
		id, _ := it["existing_object_id"].(string)
		name, ok := names[id]
		if !ok {
			out.hidden++
			continue
		}
		it["existing_name"] = name
		it["existing_source_ids"] = c.visibleSources(sight, it["existing_source_ids"])
		out.items = append(out.items, it)
	}
	return out
}

// visibleSources keeps the sources of an object the caller reads.
func (c *call) visibleSources(sight *sight, v any) []any {
	out := []any{}
	list, _ := v.([]any)
	for _, s := range list {
		if id, _ := s.(string); id != "" && sight.source(id) {
			out = append(out, id)
		}
	}
	return out
}
