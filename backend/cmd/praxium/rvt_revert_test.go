package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
)

// rvtDefs runs `praxium definitions ...` in this process.
func rvtDefs(t *testing.T, d wiring, args ...string) (code int, out, errOut string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code = execute(append([]string{"definitions"}, args...), &stdout, &stderr, d)
	return code, stdout.String(), stderr.String()
}

// rvtOrgFile is a file of organization properties on the physical server, with the properties given as JSON.
func rvtOrgFile(t *testing.T, props ...string) string {
	t.Helper()
	return writeModelFile(t, `{"format":"praxium-org-model","version":1,"overlays":[{"type":"PhysicalServer","properties":[`+strings.Join(props, ",")+`]}]}`)
}

const (
	rvtDept   = `{"name":"org.management_department","value_type":"string"}`
	rvtYear   = `{"name":"org.introduced_year","value_type":"integer"}`
	rvtOwner  = `{"name":"org.rack_owner","value_type":"string"}`
	rvtTypo   = `{"name":"org.rack_ownr","value_type":"string"}`
	rvtYearTx = `{"name":"org.introduced_year","value_type":"string"}`
)

// rvtApply is `praxium model apply` that must store a set.
func rvtApply(t *testing.T, d wiring, dir, file string) string {
	t.Helper()
	code, out, errOut := modelCmd(t, d, "apply", "-file", file, "-data-dir", dir)
	if code != exitOK || !strings.Contains(out, "stored D-") {
		t.Fatalf("apply: %d %s%s", code, out, errOut)
	}
	return out
}

// rvtProp is a property as "model export" writes it.
type rvtProp struct {
	ID     string  `json:"id"`
	AttrNo float64 `json:"attr_no"`
	Status string  `json:"status"`
	Type   string  `json:"value_type"`
}

// rvtExported are the stored properties of the head, by name.
func rvtExported(t *testing.T, d wiring, dir string) map[string]rvtProp {
	t.Helper()
	_, out, _ := modelCmd(t, d, "export", "-data-dir", dir)
	var f struct {
		Overlays []struct {
			Properties []struct {
				Name string `json:"name"`
				rvtProp
			} `json:"properties"`
		} `json:"overlays"`
	}
	if err := json.Unmarshal([]byte(out), &f); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got := map[string]rvtProp{}
	for _, o := range f.Overlays {
		for _, p := range o.Properties {
			got[p.Name] = p.rvtProp
		}
	}
	return got
}

// rvtRevert is `praxium definitions revert --json` and its report.
func rvtRevert(t *testing.T, d wiring, args ...string) (int, revertReport, string) {
	t.Helper()
	code, out, errOut := rvtDefs(t, d, append([]string{"revert", "--json"}, args...)...)
	var rep revertReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("the report: %v\n%s%s", err, out, errOut)
	}
	return code, rep, errOut
}

// rvtNotes are the notes of a report as name: what.
func rvtNotes(rep revertReport) map[string]string {
	out := map[string]string{}
	for _, n := range rep.Properties {
		out[n.Name+" "+n.Property] = n.What
	}
	return out
}

// [REQ-811] [REQ-367]
// A property no mapping of any merged set has named is removed by leaving it out of the file: check shows it, apply
// deletes it, and its name can be given again with another value type, with a new id and a new number. An overlay left
// out whose every property is removed leaves the definitions. A property a mapping named under an old name stays.
func TestRvtModelApplyRemovesAPropertyNoMappingUsed(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	before := rvtExported(t, d, dir)
	onlyDept := rvtOrgFile(t, rvtDept)
	code, out, _ := modelCmd(t, d, "check", "-file", onlyDept, "-data-dir", dir)
	if code != exitOK || !strings.Contains(out, "Removed") || !strings.Contains(out, "org.introduced_year is removed") ||
		!strings.Contains(out, "and remove 1 that no mapping ever used") {
		t.Fatalf("check shows the removal: %d %s", code, out)
	}
	_, out, _ = modelCmd(t, d, "check", "-file", onlyDept, "-data-dir", dir, "--json")
	if !strings.Contains(out, `"removed": 1`) || !strings.Contains(out, `"kind": "removed"`) {
		t.Errorf("check as JSON: %s", out)
	}
	if out = rvtApply(t, d, dir, onlyDept); !strings.Contains(out, "stored D-2") || !strings.Contains(out, "1 removed (no mapping ever used them)") {
		t.Fatalf("apply removes it: %s", out)
	}
	if after := rvtExported(t, d, dir); len(after) != 1 || after["org.management_department"] != before["org.management_department"] {
		t.Fatalf("the property is gone and the other is as it was: %v", after)
	}
	rvtApply(t, d, dir, rvtOrgFile(t, rvtDept, rvtYearTx))
	again := rvtExported(t, d, dir)["org.introduced_year"]
	if again.ID != "pr.org.physical_server.introduced_year_2" || again.AttrNo != 100002 || again.Type != "string" ||
		again.AttrNo == before["org.introduced_year"].AttrNo {
		t.Fatalf("the name is given again with a new id and number: %+v (before %+v)", again, before["org.introduced_year"])
	}
	// An overlay the file leaves out whose properties no mapping used leaves the definitions.
	code, out, errOut := modelCmd(t, d, "apply", "-file", writeModelFile(t, `{"format":"praxium-org-model","version":1,"overlays":[]}`), "-data-dir", dir)
	if code != exitOK || !strings.Contains(out, "2 removed") {
		t.Fatalf("every property out: %d %s%s", code, out, errOut)
	}
	if _, out, _ = modelCmd(t, d, "show", "-data-dir", dir); !strings.Contains(out, "no organization properties are stored") {
		t.Errorf("no overlay is left: %s", out)
	}
	// A rename keeps the old name as an alias; a mapping that named the old name used the property.
	renamed := filepath.Join(t.TempDir(), "data")
	rvtApply(t, d, renamed, rvtOrgFile(t, `{"name":"org.dept","value_type":"string"}`, rvtYear))
	rvtUseThenDrop(t, d, renamed, "PhysicalServer", "org.dept")
	exported := rvtExported(t, d, renamed)
	rvtApply(t, d, renamed, rvtOrgFile(t, `{"id":"`+exported["org.dept"].ID+`","name":"org.department","value_type":"string"}`, rvtYear))
	code, out, _ = modelCmd(t, d, "apply", "-file", rvtOrgFile(t, rvtYear), "-data-dir", renamed)
	if code != exitFailure || !strings.Contains(out, "org.department is gone") {
		t.Errorf("a property a mapping named under its old name is breaking to leave out: %d %s", code, out)
	}
}

// [REQ-798] [REQ-799]
// The revert of the operator's scenario: a property added after D-1 that a mapping used is deprecated, one nobody used
// is removed, the source and the mapping D-1 did not have leave; a dry run stores nothing; the revert of the revert
// gives the set before it again, hash and all, with the same ids and numbers; -scope org that would leave a mapping on
// a deprecated property is refused with the property.
func TestRvtRevertTheOperatorsScenario(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	rvtApply(t, d, dir, rvtOrgFile(t, rvtDept, rvtYear, rvtOwner, rvtTypo))
	ledger := writeLedger(t, "org.rack_owner")
	if code, out, errOut := impRun(t, d, "-data-dir", dir, "-source", ledger.source, "-mapping", ledger.mapping); code != exitOK || !strings.Contains(out, "stored D-3") {
		t.Fatalf("the import: %d %s%s", code, out, errOut)
	}
	d3, _ := impItems(t, d, dir)
	numbers := rvtExported(t, d, dir)
	raw, err := os.ReadFile(filepath.Join(dir, definitionsfile.FileName))
	if err != nil {
		t.Fatal(err)
	}
	// -scope org keeps the mapping, which uses a property the revert would deprecate.
	code, rep, errOut := rvtRevert(t, d, "-to", "D-1", "-data-dir", dir, "-scope", "org")
	if code != exitFailure || !strings.Contains(rep.Refused, "org.rack_owner") || !strings.Contains(rep.Refused, "-scope org keeps") || !strings.Contains(errOut, "refused") {
		t.Fatalf("-scope org: %d %+v %s", code, rep, errOut)
	}
	code, rep, _ = rvtRevert(t, d, "-to", "1", "-data-dir", dir, "-dry-run")
	if code != exitOK || !rep.DryRun || rep.Head != 3 || len(rep.Items) != 3 ||
		rvtNotes(rep)["org.rack_owner "+numbers["org.rack_owner"].ID] != "deprecated" || rvtNotes(rep)["org.rack_ownr "+numbers["org.rack_ownr"].ID] != "removed" {
		t.Fatalf("the dry run: %d %+v", code, rep)
	}
	if now, _ := os.ReadFile(filepath.Join(dir, definitionsfile.FileName)); !bytes.Equal(now, raw) {
		t.Fatal("a dry run and a refused revert store nothing")
	}
	code, out, errOut := rvtDefs(t, d, "revert", "-to", "D-1", "-data-dir", dir, "-m", "the owner was a mistake")
	if code != exitOK || !strings.Contains(out, "stored D-4") || !strings.Contains(out, "deprecated  PhysicalServer org.rack_owner") ||
		!strings.Contains(out, "removed     PhysicalServer org.rack_ownr") || !strings.Contains(out, "remove  mapping") {
		t.Fatalf("the revert: %d %s%s", code, out, errOut)
	}
	after := rvtExported(t, d, dir)
	if after["org.rack_owner"].Status != "deprecated" || after["org.rack_owner"].AttrNo != numbers["org.rack_owner"].AttrNo || len(after) != 3 {
		t.Fatalf("after the revert: %v", after)
	}
	if head, items := impItems(t, d, dir); head != 4 || len(items) != 1 {
		t.Fatalf("the source and the mapping D-1 did not have leave: D-%d %v", head, items)
	}
	_, out, _ = rvtDefs(t, d, "history", "-data-dir", dir)
	if !strings.Contains(out, "D-4") || !strings.Contains(out, "restore") || !strings.Contains(out, "(brings back D-1)") || !strings.Contains(out, "the owner was a mistake") {
		t.Errorf("the history: %s", out)
	}
	// The revert of the revert.
	if code, out, errOut = rvtDefs(t, d, "revert", "-to", "D-3", "-data-dir", dir); code != exitOK || !strings.Contains(out, "stored D-5") ||
		!strings.Contains(out, "revived     PhysicalServer org.rack_ownr") {
		t.Fatalf("the revert of the revert: %d %s%s", code, out, errOut)
	}
	st, err := openModelState(dir, true, d.deps)
	if err != nil {
		t.Fatal(err)
	}
	set3, _ := st.svc.Set(t.Context(), 3)
	if st.head.Hash != set3.Hash || st.head.Origin != "restore" {
		t.Errorf("the same content as D-3 has its hash: %s %s", st.head.Hash, set3.Hash)
	}
	if again := rvtExported(t, d, dir); again["org.rack_owner"] != numbers["org.rack_owner"] || again["org.rack_ownr"] != numbers["org.rack_ownr"] {
		t.Errorf("the same ids and numbers: %v %v", again, numbers)
	}
	if head, items := impItems(t, d, dir); head != 5 || items["mapping/src_asset_ledger"].ContentHash != rvtItemHash(t, d, dir, 3, "mapping/src_asset_ledger") {
		t.Errorf("the mapping comes back as D-%d had it: %v", d3, items)
	}
	if code, out, _ = rvtDefs(t, d, "revert", "-to", "D-5", "-data-dir", dir); code != exitOK || !strings.Contains(out, "nothing to change") {
		t.Errorf("a revert to the head: %d %s", code, out)
	}
}

// rvtItemHash is the content hash of an item of a set, by kind and name.
func rvtItemHash(t *testing.T, d wiring, dir string, no int64, key string) string {
	t.Helper()
	st, err := openModelState(dir, true, d.deps)
	if err != nil {
		t.Fatal(err)
	}
	items, err := st.svc.SetItems(t.Context(), no)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind+"/"+it.Name == key {
			return it.ContentHash
		}
	}
	return ""
}

// [REQ-798]
// A mapping the revert brings back that uses a property the head deprecated, which going back would break, is refused
// with the property and what to do; the store stays as it was.
func TestRvtRevertRefusesAMappingOnAPropertyTheHeadDeprecated(t *testing.T) {
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	grade := `{"name":"org.grade","value_type":"enum","enum_values":["gold"]}`
	rvtApply(t, d, dir, rvtOrgFile(t, rvtDept, rvtYear, grade))
	for _, attr := range []string{"org.grade", "org.management_department"} {
		ledger := writeLedger(t, attr)
		if code, out, errOut := impRun(t, d, "-data-dir", dir, "-source", ledger.source, "-mapping", ledger.mapping); code != exitOK {
			t.Fatalf("the import of %s: %d %s%s", attr, code, out, errOut)
		}
	}
	rvtApply(t, d, dir, rvtOrgFile(t, rvtDept, rvtYear, `{"name":"org.grade","value_type":"enum","enum_values":["gold","silver"],"status":"deprecated"}`))
	raw, _ := os.ReadFile(filepath.Join(dir, definitionsfile.FileName))
	for _, dry := range []bool{true, false} {
		args := []string{"-to", "D-2", "-data-dir", dir}
		if dry {
			args = append(args, "-dry-run")
		}
		code, rep, errOut := rvtRevert(t, d, args...)
		if code != exitFailure || !strings.Contains(rep.Refused, "org.grade") || !strings.Contains(rep.Refused, "the property has to come back too") ||
			rvtNotes(rep)["org.grade "+rvtExported(t, d, dir)["org.grade"].ID] != "kept" || errOut == "" {
			t.Errorf("dry %v: %d %+v %s", dry, code, rep, errOut)
		}
	}
	if now, _ := os.ReadFile(filepath.Join(dir, definitionsfile.FileName)); !bytes.Equal(now, raw) {
		t.Fatal("a refused revert stores nothing")
	}
}

// [REQ-798]
// A store without organization properties goes back exactly: the mapping of D-1 again, and the hash of D-1.
func TestRvtRevertOfMappingsAloneIsTheSetItself(t *testing.T) {
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	for _, feed := range []string{"f_one", "f_two"} {
		if code, out, errOut := impImport(t, d, dir, impSource("src_rvt", "ds_rvt"), impMapping("", impFeed(feed, "ds_rvt"))); code != exitOK {
			t.Fatalf("the import: %d %s%s", code, out, errOut)
		}
	}
	code, rep, _ := rvtRevert(t, d, "-to", "D-1", "-data-dir", dir)
	if code != exitOK || !rep.Reverted || rep.Set != 3 || len(rep.Properties) != 0 || len(rep.Items) != 1 || rep.Items[0].Kind != "mapping" {
		t.Fatalf("the revert: %d %+v", code, rep)
	}
	st, err := openModelState(dir, true, d.deps)
	if err != nil {
		t.Fatal(err)
	}
	set1, _ := st.svc.Set(t.Context(), 1)
	if st.head.Hash != set1.Hash || rep.Hash != set1.Hash {
		t.Errorf("the hash of D-1: %s %s", st.head.Hash, set1.Hash)
	}
}

// [REQ-799] [REQ-811]
// A property removed, then its name given again with another value type: going back to the set with the old one keeps
// the head's when a mapping used it (deprecated) and does not bring the old one back; when nobody used the new one, the
// old one comes back with its id and number.
func TestRvtRevertAndANameGivenAgain(t *testing.T) {
	d := modelWiring(t)
	for _, used := range []bool{true, false} {
		dir, _ := appliedFolder(t, d)
		first := rvtExported(t, d, dir)["org.introduced_year"]
		rvtApply(t, d, dir, rvtOrgFile(t, rvtDept))
		rvtApply(t, d, dir, rvtOrgFile(t, rvtDept, rvtYearTx))
		second := rvtExported(t, d, dir)["org.introduced_year"]
		if second.ID == first.ID || second.AttrNo == first.AttrNo {
			t.Fatalf("a new id and number: %+v %+v", first, second)
		}
		if used {
			rvtUseThenDrop(t, d, dir, "PhysicalServer", "org.introduced_year")
		}
		code, rep, errOut := rvtRevert(t, d, "-to", "D-1", "-data-dir", dir)
		got := rvtExported(t, d, dir)["org.introduced_year"]
		notes := rvtNotes(rep)
		switch {
		case code != exitOK:
			t.Fatalf("used %v: %d %+v %s", used, code, rep, errOut)
		case used && (got.ID != second.ID || got.Status != "deprecated" || notes["org.introduced_year "+first.ID] != "not_revived"):
			t.Errorf("the head's stays: %+v %v", got, notes)
		case !used && (got != first || notes["org.introduced_year "+first.ID] != "revived" || notes["org.introduced_year "+second.ID] != "removed"):
			t.Errorf("the old one comes back: %+v %v", got, notes)
		}
	}
}

// [REQ-798]
// The history lists the sets newest first with what made them, as text and as JSON; the command lines that are wrong
// say so.
func TestRvtDefinitionsHistoryAndTheCommandLines(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	code, out, _ := rvtDefs(t, d, "history", "-data-dir", dir)
	if code != exitOK || !strings.HasPrefix(out, "D-1 ") || !strings.Contains(out, "change") || !strings.Contains(out, "P-") || !strings.Contains(out, "first") {
		t.Fatalf("the history: %d %s", code, out)
	}
	_, out, _ = rvtDefs(t, d, "history", "-data-dir", dir, "--json", "-limit", "5")
	var rows []definitionSetRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 1 || rows[0].Set != 1 || len(rows[0].Hash) < 16 || rows[0].ProposalID == "" || rows[0].Origin != "change" {
		t.Fatalf("as JSON: %v %s", err, out)
	}
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.MkdirAll(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	if code, out, _ = rvtDefs(t, d, "history", "-data-dir", empty); code != exitOK || !strings.Contains(out, "no definitions are stored yet") {
		t.Errorf("an empty folder: %d %s", code, out)
	}
	if code, _, errOut := rvtDefs(t, d, "revert", "-to", "D-1", "-data-dir", empty); code != exitFailure || !strings.Contains(errOut, "no definitions are stored") {
		t.Errorf("a revert without definitions: %d %s", code, errOut)
	}
	if code, _, errOut := rvtDefs(t, d, "revert", "-to", "D-9", "-data-dir", dir); code != exitFailure || !strings.Contains(errOut, "no definition set D-9") {
		t.Errorf("a set that does not exist: %d %s", code, errOut)
	}
	for name, args := range map[string][]string{
		"no command":      {},
		"another command": {"status"},
		"no folder":       {"history"},
		"no set":          {"revert", "-data-dir", dir},
		"a bad set":       {"revert", "-to", "D-x", "-data-dir", dir},
		"a bad scope":     {"revert", "-to", "D-1", "-scope", "mappings", "-data-dir", dir},
		"an argument":     {"history", "-data-dir", dir, "more"},
		"an unknown flag": {"history", "-data-dir", dir, "-to", "D-1"},
		"a bad limit":     {"history", "-data-dir", dir, "-limit", "-1"},
	} {
		if code, _, errOut := rvtDefs(t, d, args...); code != exitUsage || !strings.Contains(errOut, "usage: praxium definitions") {
			t.Errorf("%s: %d %s", name, code, errOut)
		}
	}
	for _, path := range []string{"definitions", "definitions history", "definitions revert"} {
		if code, out, _ := helpRun(t, append(strings.Fields(path), "--help")...); code != exitOK || !strings.HasPrefix(out, "usage: praxium definitions") {
			t.Errorf("help of %s: %d %s", path, code, out)
		}
	}
	if _, out, _ := helpRun(t, "--help"); !strings.Contains(out, "definitions revert") {
		t.Errorf("the list of commands has the revert")
	}
}
