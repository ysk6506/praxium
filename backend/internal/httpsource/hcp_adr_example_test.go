package httpsource

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// hcpExample4Src is example 4 of ADR-0239 as it is written there, with the address of the test server and no secret. A test of cmd/praxium holds
// this text to the ADR, so that the example cannot drift from what the program does (the unit may not read files).
const hcpExample4Src = `{
  "connection": {"base_url": "https://api.example.test/v1", "follow_scope": "origin", "auth": {"kind": "none"},
                 "requests_per_second": 2, "max_concurrent_requests": 1},
  "reads": [{"id": "rd_tree", "max_requests": 3000, "steps": [
    {"id": "systems", "request": {"path": "/Systems"}, "items": "Members", "pagination": {"kind": "none"}},
    {"id": "system",  "request": {"follow": "{from.href}"},
     "from": {"values": {"href": "[\"@odata.id\"]"}}},
    {"id": "chassis", "request": {"follow": "{from.href}", "on_not_found": "skip"},
     "from": {"values": {"href": "Links.Chassis[*][\"@odata.id\"]", "sys": "Id"}}}]}],
  "datasets": [
    {"id": "ds_system",  "read": "rd_tree", "step": "system",  "natural_key": ["id"],
     "columns": [{"name": "id", "paths": ["Id"]}, {"name": "model", "paths": ["Model"]}]},
    {"id": "ds_nic",     "read": "rd_tree", "step": "systems", "expand": "NetworkAdapters", "natural_key": ["system", "mac"],
     "columns": [{"name": "system", "paths": ["^.Id"]}, {"name": "mac", "paths": ["Mac"], "transform": ["lower"]}]},
    {"id": "ds_chassis", "read": "rd_tree", "step": "chassis", "natural_key": ["system", "id"],
     "columns": [{"name": "system", "paths": ["^.sys"]}, {"name": "id", "paths": ["Id"]}]}]
}`

func hcpExample4() string {
	return `{"version":1,"id":"` + hsSource + `","adapter":"http",` + strings.TrimPrefix(strings.TrimSpace(hcpExample4Src), "{")
}

func hcpExample4Server(_ int, r hsRequest) hsReply {
	nics := `"NetworkAdapters":[{"Mac":"AA:01"},{"Mac":"AA:02"}]`
	switch r.hsPath() {
	case "/v1/Systems":
		return hsJSON(`{"Members":[{"@odata.id":"/v1/Systems/S1","Id":"S1",` + nics + `},{"@odata.id":"/v1/Systems/S2","Id":"S2",` + nics + `}]}`)
	case "/v1/Systems/S1", "/v1/Systems/S2":
		id := strings.TrimPrefix(r.hsPath(), "/v1/Systems/")
		return hsJSON(`{"Id":"` + id + `","Model":"M-` + id + `","Links":{"Chassis":[{"@odata.id":"/v1/Chassis/C-` + id + `"}]}}`)
	case "/v1/Chassis/C-S1", "/v1/Chassis/C-S2":
		return hsJSON(`{"Id":"` + strings.TrimPrefix(r.hsPath(), "/v1/Chassis/") + `"}`)
	}
	return hsStatus(404)
}

// [REQ-1823]
// Example 4 of ADR-0239 is a source the validator accepts and the reader reads: three datasets share one read, the one with expand opens the arrays
// of the records of its step. A test of cmd/praxium holds the text to the ADR.
func TestHcpExampleFourOfAdr0239IsReadEndToEnd(t *testing.T) {
	g := hsNew(t, hcpExample4(), hcpExample4Server)
	want := map[string][]string{
		"ds_system":  {"S1|M-S1", "S2|M-S2"},
		"ds_nic":     {"S1|aa:01", "S1|aa:02", "S2|aa:01", "S2|aa:02"},
		"ds_chassis": {"S1|C-S1", "S2|C-S2"},
	}
	cols := map[string][]string{"ds_system": {"id", "model"}, "ds_nic": {"system", "mac"}, "ds_chassis": {"system", "id"}}
	for _, ds := range g.hsDef.Datasets {
		pages, err := g.hsReadDS(ds, ingest.PageOptions{})
		if err != nil {
			t.Fatalf("%s: %v", ds.ID, err)
		}
		if got := hlrRows(pages, cols[ds.ID]...); strings.Join(got, ",") != strings.Join(want[ds.ID], ",") {
			t.Errorf("%s: rows %v, want %v", ds.ID, got, want[ds.ID])
		}
		if end := pages[len(pages)-1].End; !end.Complete {
			t.Errorf("%s: %+v", ds.ID, end)
		}
	}
}
