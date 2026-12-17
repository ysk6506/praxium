package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/cli"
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

// [REQ-1864] The line of a 412 says what changed only when the server said: a list names the values, an empty list says no value differs, and a missing list
// says nothing (the server did not know, and "nothing changed" would be false).
func TestRcsCLISaysWhatChangedOnlyWhenTheServerSaid(t *testing.T) {
	known := (&cli.ProblemError{Code: "conflict.version_mismatch", Status: 412, ChangedFields: []string{"/threshold/within", "/period"}}).Error()
	same := (&cli.ProblemError{Code: "conflict.version_mismatch", Status: 412, ChangedFields: []string{}}).Error()
	unknown := (&cli.ProblemError{Code: "conflict.version_mismatch", Status: 412}).Error()
	if !strings.Contains(known, "changed since you read it: /threshold/within, /period") || !strings.Contains(same, "no value differs") || strings.Contains(unknown, "changed since") {
		t.Errorf("known: %q\nsame: %q\nunknown: %q", known, same, unknown)
	}
}
