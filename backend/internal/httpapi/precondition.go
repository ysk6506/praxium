package httpapi

import (
	"encoding/json"
	"strings"
)

// One way to change what others may change too (ADR-0225): the answer that reads a resource carries its entity tag (the ETag header, and the field "etag" in a
// list), and a change or a delete of it names that tag in If-Match. Without the header the answer is 428 (invalid_input.precondition_required), with a tag that
// is no longer the resource's 412 (conflict.version_mismatch) with the tag it has now in current_etag and in the ETag header. "*" means any tag, a list of tags
// any of them, and a weak tag the same as the strong one.

// ifMatch holds a change to the tag the caller read the resource with. It answers the problem itself and says false when the change must not go on.
func (c *call) ifMatch(current string) bool {
	return c.ifMatchChanged(current, nil)
}

// ifMatchChanged is ifMatch for a resource that keeps its earlier forms: changed says which fields differ between the tag the caller sent and the current
// one (nil when it cannot tell, and then the answer leaves changed_fields out).
func (c *call) ifMatchChanged(current string, changed func(sent string) []string) bool {
	got := c.r.Header.Get("If-Match")
	switch {
	case strings.TrimSpace(got) == "":
		c.fail("invalid_input.precondition_required", nil)
	case matchesETag(got, current):
		return true
	default:
		if current != "" {
			c.w.Header().Set("ETag", current)
		}
		var fields []string
		if changed != nil {
			fields = changed(got)
		}
		c.failWith("conflict.version_mismatch", map[string]any{"current_etag": current}, fields, nil)
	}
	return false
}

// tagOfFields is the entity tag of the fields that make a resource what it is now: the same fields give the same tag, whatever the order of the keys.
func tagOfFields(fields map[string]any) string {
	data, _ := json.Marshal(fields)
	return digestETag(data)
}

// pick copies the named keys of a view.
func pick(m map[string]any, keys ...string) map[string]any {
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		out[k] = m[k]
	}
	return out
}
