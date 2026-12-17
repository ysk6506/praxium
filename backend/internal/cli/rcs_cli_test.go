package cli_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// [REQ-1861] The command line reads the one list shape: the rows of a find are the data of the answer, the counts ride in the meta, and the
// object of a name is found with the one search and then read by its id.
func TestRcsCLIReadsTheOneListShape(t *testing.T) {
	f := newKGFake(t)
	fake := &fakeServer{Server: f.Server}

	code, out, errOut := run(t, fake, "--json", "query", "find", "--type", "Rack")
	if code != 0 {
		t.Fatalf("find: code %d: %s", code, errOut)
	}
	var got struct {
		Data []map[string]any `json:"data"`
		Meta map[string]any   `json:"meta"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Data) != 2 || got.Meta["counts_by_type"] == nil {
		t.Fatalf("find --json is data[] and meta: %v\n%s", err, out)
	}
	if last := f.got[len(f.got)-1]; last.method != "POST" || !strings.HasSuffix(last.path, "/objects:search") {
		t.Fatalf("find asked %s %s", last.method, last.path)
	}

	code, out, errOut = run(t, fake, "query", "get", "--identifier", "redfish_system_id:x")
	if code != 0 || !strings.Contains(out, "PhysicalServer") {
		t.Fatalf("get by identifier: code %d: %s\n%s", code, errOut, out)
	}
	n := len(f.got)
	if f.got[n-2].method != "POST" || !strings.HasSuffix(f.got[n-2].path, "/objects:search") ||
		!strings.Contains(f.got[n-2].body, `"identifier":{"scheme":"redfish_system_id","value":"x"}`) {
		t.Fatalf("the identifier is looked up with the one search: %+v", f.got[n-2])
	}
	if f.got[n-1].method != "GET" || !strings.Contains(f.got[n-1].path, "/objects/obj_") {
		t.Fatalf("then the object is read by its id: %+v", f.got[n-1])
	}

	code, out, errOut = run(t, fake, "kg", "list")
	if code != 0 || !strings.HasPrefix(out, "ID ") || !strings.Contains(out, "ALIAS") {
		t.Fatalf("kg list shows the id and the alias: code %d %s\n%s", code, errOut, out)
	}
}
