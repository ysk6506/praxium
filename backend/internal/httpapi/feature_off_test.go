package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// [REQ-1190] A feature the server does not offer is answered one way (ADR-0214): 503 server.feature_disabled, with the name of the feature and, when
// there is one, the flag that turns it on and the store it needs. The events, the audit record and the management of accounts are three of the six places.
func TestFeaturesTheServerDoesNotOfferAreAnsweredAlike(t *testing.T) {
	h := newHarness(t, access.RoleAdmin)
	for _, c := range []struct{ target, feature, flag string }{
		{"/v1/events", "events", "-source-ingestion"},
		{"/v1/events/stream", "events", "-source-ingestion"},
		{"/v1/audit-records", "access_management", "-mode production"},
		{"/v1/grants", "access_management", "-mode production"},
		{"/v1/users", "access_management", "-mode production"},
	} {
		r := h.get(c.target)
		if r.status != http.StatusServiceUnavailable || r.code(t) != "server.feature_disabled" {
			t.Errorf("%s: %d %s", c.target, r.status, r.body)
			continue
		}
		params := irParams(t, r)
		if params["feature"] != c.feature || params["flag"] != c.flag {
			t.Errorf("%s: params %v, want feature %s and flag %s", c.target, params, c.feature, c.flag)
		}
		if r.header.Get("Retry-After") != "" {
			t.Errorf("%s: a feature that is off is not to be retried, yet the answer has Retry-After", c.target)
		}
	}
}
