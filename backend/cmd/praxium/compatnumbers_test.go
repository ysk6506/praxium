package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// [REQ-1192] praxium version --compat also says the computation rules and the migrations of the build, and for each release whose record has them which of
// them differ: the rules stop the first run of each source, the migrations only add. They do not change whether the build can be taken back.
func TestVersionCompatSaysTheComputationRulesAndTheMigrations(t *testing.T) {
	d := modelWiring(t)
	var out, errOut bytes.Buffer
	var rep compatReport
	if code := execute([]string{"version", "--compat", "--json"}, &out, &errOut, d); code != exitOK || json.Unmarshal(out.Bytes(), &rep) != nil {
		t.Fatalf("version --compat --json: %d %s%s", code, out.String(), errOut.String())
	}
	if rep.Numbers["computation_rules"] == 0 || rep.Numbers["migrations"] == 0 {
		t.Fatalf("the numbers of the build: %v", rep.Numbers)
	}
	for _, l := range rep.Releases {
		if l.Version == "0.1.0-beta.1" && len(l.Changed) != 2 {
			t.Errorf("the record of beta.1 has both numbers and the build differs: %+v", l)
		}
		if l.Version == "0" && len(l.Changed) != 0 {
			t.Errorf("a record that has no numbers says nothing of them: %+v", l)
		}
	}
	out.Reset()
	if code := execute([]string{"version", "--compat"}, &out, &errOut, d); code != exitOK || !strings.Contains(out.String(), "numbers:") ||
		!strings.Contains(out.String(), "computation_rules_changed") {
		t.Fatalf("for a person: %d\n%s", code, out.String())
	}
	out.Reset()
	if code := execute([]string{"version", "--record", "9.9.9"}, &out, &errOut, d); code != exitOK {
		t.Fatal(errOut.String())
	}
	if rec, err := pgschema.ParseRelease(out.Bytes()); err != nil || rec.Numbers["computation_rules"] != rep.Numbers["computation_rules"] || rec.Numbers["migrations"] != rep.Numbers["migrations"] {
		t.Fatalf("the record of this build keeps its numbers: %+v %v", rec.Numbers, err)
	}

	lines := []compatLine{{Version: "1", Back: backCan, Raised: []string{}, Changed: []string{}}, {Version: "2", Back: backCan, Raised: []string{}, Changed: []string{}}}
	releases := []pgschema.Release{{Version: "1", Numbers: map[string]int{"computation_rules": 5, "migrations": 9}}, {Version: "2", Numbers: map[string]int{"computation_rules": 6}}}
	withNumbers(lines, releases, map[string]int{"computation_rules": 5, "migrations": 12})
	if len(lines[0].Changed) != 1 || lines[0].Changed[0] != "migrations 9 -> 12" || len(lines[1].Changed) != 1 || lines[1].Changed[0] != "computation_rules 6 -> 5" {
		t.Fatalf("the differences (down as well as up): %+v", lines)
	}
	if lines[0].Back != backCan {
		t.Fatalf("a number that is not a format does not change the way back: %+v", lines[0])
	}
}
