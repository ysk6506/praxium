package mcpapi

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// REQ-503: every row of the table of kg-mcp.md 2.1 is held by a test that sends the call over HTTP to a server that runs the handler (newWireRig) and
// compares what the answer means (the status, the code, the members) and not its bytes. The tests of the rows are in table_new_test.go,
// table_old_test.go (N, O, H, U), access_test.go (X3 to X9) and guard_test.go (X1, X2, X10); this file holds what the rows have in common and the check that
// the table and the tests do not part.

// sameMeaning says whether two bodies are the same JSON value, whatever the order of the members and the spacing.
func sameMeaning(t *testing.T, a, b []byte) bool {
	t.Helper()
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatalf("not JSON: %q", a)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatalf("not JSON: %q", b)
	}
	return reflect.DeepEqual(x, y)
}

func TestSameMeaningIgnoresOrderAndSpacing(t *testing.T) {
	if !sameMeaning(t, []byte(`{"a":1,"b":[1,2]}`), []byte("{ \"b\": [1, 2],\n \"a\": 1 }")) || sameMeaning(t, []byte(`{"a":1}`), []byte(`{"a":2}`)) {
		t.Fatal("the comparison is of the value")
	}
}

var (
	tableRow   = regexp.MustCompile(`(?m)^\| ([NOHUX][0-9]+) \|`)
	testRowTag = regexp.MustCompile(`t\.Run\("([NOHUX][0-9]+)[ :]|// \[REQ-[0-9]+\](?: \[REQ-[0-9]+\])* (?:Security test [0-9]+ and )?rows? ([NOHUX][0-9]+)(?: (?:and|to) ([NOHUX][0-9]+))?|TestRow([NOHUX][0-9]+)|TestTransportRowsX5ToX9`)
)

// [REQ-503]
// The table of the versions has 38 rows and each of them is named in a test that sends it over HTTP: a row that is added to the table, or taken from the
// tests, fails here.
func TestEveryRowOfTheVersionTableIsHeldByAWireTest(t *testing.T) {
	doc, err := os.ReadFile("../../../docs/design-docs/kg-mcp.md")
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, m := range tableRow.FindAllStringSubmatch(string(doc), -1) {
		rows = append(rows, m[1])
	}
	if len(rows) != 38 {
		t.Fatalf("the table has %d rows, the tests were written for 38: %v", len(rows), rows)
	}
	tested := map[string]bool{}
	for _, file := range []string{"table_new_test.go", "table_old_test.go", "access_test.go", "guard_test.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(src)
		for _, m := range testRowTag.FindAllStringSubmatch(text, -1) {
			for _, id := range m[1:] {
				if id != "" {
					tested[id] = true
				}
			}
		}
		if strings.Contains(text, "TestTransportRowsX5ToX9") {
			for _, id := range []string{"X5", "X6", "X7", "X8", "X9"} {
				tested[id] = true
			}
		}
		// a row is held over HTTP only in a test that uses a rig with a server
		for _, name := range regexp.MustCompile(`func (Test\w+)\(t \*testing\.T\) \{\n\trg := (newRig|newWireRig)`).FindAllStringSubmatch(text, -1) {
			if name[2] == "newRig" && (strings.HasPrefix(name[1], "TestTable") || strings.HasPrefix(name[1], "TestRow") || name[1] == "TestTransportRowsX5ToX9") {
				t.Errorf("%s is the test of a row of the table and has to send its calls over HTTP (newWireRig)", name[1])
			}
		}
	}
	var missing []string
	for _, id := range rows {
		if !tested[id] {
			missing = append(missing, id)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("the rows with no test: %v", missing)
	}
}
