package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// [REQ-1521]
// A POST that is not safe is asked for its Idempotency-Key once, after the caller is known to be allowed and before the body is read: a call with no key and a
// body that is not JSON is told the key is missing, and with a key it goes on to its handler.
func TestAnUnsafePostNeedsItsKeyBeforeItsBodyIsRead(t *testing.T) {
	h := newSampleHarness(t, access.RoleAdmin)
	body := sample{method: http.MethodPost, target: "/v1/users", body: `{not json`}
	noKey := h.send(body, true, "Idempotency-Key", "")
	if noKey.status != http.StatusBadRequest || noKey.code(t) != "invalid_input.idempotency_key_required" {
		t.Fatalf("no key: %d %s", noKey.status, noKey.body)
	}
	short := h.send(body, true, "Idempotency-Key", "short")
	if short.code(t) != "invalid_input.idempotency_key_required" {
		t.Fatalf("a key of 5 characters: %d %s", short.status, short.body)
	}
	keyed := h.send(body, true, "Idempotency-Key", "required-key-0001")
	if keyed.code(t) == "invalid_input.idempotency_key_required" {
		t.Fatalf("a call with a key goes on to its handler: %d %s", keyed.status, keyed.body)
	}
	// a caller who may not call is refused for that, not for the key
	viewer := newSampleHarness(t, access.RoleViewer)
	if r := viewer.send(body, true, "Idempotency-Key", ""); r.status != http.StatusForbidden {
		t.Fatalf("a viewer without a key: %d %s", r.status, r.body)
	}
}

// [REQ-1522]
// A safe POST (a closed question) takes no key.
func TestASafePostNeedsNoKey(t *testing.T) {
	h := newSampleHarness(t, access.RoleViewer)
	r := h.send(sample{method: http.MethodPost, target: "/v1/kgs/main/queries:find", body: `{}`}, true, "Idempotency-Key", "")
	if r.status != http.StatusOK {
		t.Fatalf("a question without a key: %d %s", r.status, r.body)
	}
}

// [REQ-1501]
// The capabilities say the cap the totals stop at.
func TestCapabilitiesSayTheTotalCap(t *testing.T) {
	h := newSampleHarness(t, access.RoleViewer)
	r := h.send(sample{method: http.MethodGet, target: "/v1/capabilities"}, true)
	var got struct {
		Data struct {
			Limits struct {
				TotalCap int `json:"total_cap"`
			} `json:"limits"`
		} `json:"data"`
	}
	if err := json.Unmarshal(r.body, &got); err != nil || r.status != http.StatusOK || got.Data.Limits.TotalCap != 10000 {
		t.Fatalf("capabilities: %d %s %v", r.status, r.body, err)
	}
}
