package mcpapi

import (
	"encoding/json"
	"strings"
	"testing"
)

// [REQ-187] the short meta of a tool answer carries the health hint of the use case when it has one, and says nothing when the server judges no health.
func TestTheShortMetaCarriesTheHealthHint(t *testing.T) {
	full := map[string]any{"health_hint": map[string]any{"has_unhealthy_inputs": true, "worst_state": "failing", "total": 1,
		"items": []any{map[string]any{"resource_kind": "object_type", "resource_id": "Rack", "health_state": "failing", "cause": nil}}}}
	raw, err := json.Marshal(metaOf(full, 1))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"health_hint":{"has_unhealthy_inputs":true,"items":[{`) || !strings.Contains(string(raw), `"worst_state":"failing"`) {
		t.Errorf("meta: %s", raw)
	}
	raw, err = json.Marshal(metaOf(map[string]any{}, 1))
	if err != nil || strings.Contains(string(raw), "health_hint") {
		t.Errorf("a server that judges no health: %s %v", raw, err)
	}
}
