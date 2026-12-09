package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// [REQ-485] The answer of GET /v1/sources tells the revision of the definition and the capabilities of each dataset, and holds no address, no connection
// field and no name of a secret: the whole definition is read from the definition items (ADR-0135).
func TestSrvTheViewOfASourceHasItsRevisionAndTheCapabilitiesAndNoConnection(t *testing.T) {
	v := sourceView(ingestsvc.SourceInfo{ID: "src_a", Name: "A", Adapter: "http", Revision: "sha256:abc",
		Datasets: []ingestsvc.SourceDataset{{ID: "ds_a", Capabilities: []string{"full_read", "post_read"}}}})
	raw, _ := json.Marshal(v)
	text := string(raw)
	for _, want := range []string{`"revision":"sha256:abc"`, `"capabilities":["full_read","post_read"]`, `"last_run":null`} {
		if !strings.Contains(text, want) {
			t.Errorf("the view lacks %s: %s", want, text)
		}
	}
	for _, banned := range []string{"base_url", "secret_id", "credential", "headers", "host"} {
		if strings.Contains(text, banned) {
			t.Errorf("the view has %q: %s", banned, text)
		}
	}
}
