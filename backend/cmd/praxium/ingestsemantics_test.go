package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// [REQ-358] [REQ-360]
func TestIngestRunShowsTheRowsThatOnlyLostACellAndTheObjectsThatWait(t *testing.T) {
	dir := t.TempDir()
	servers := filepath.Join(dir, "servers.csv")
	data := "asset_id,serial_number,manufacturer,rack_asset_id,power_state\nSV-1,SN-1,Zorvane,RK-1001,sleeping\nSV-2,SN-9,Zorvane,RK-1001,on\n"
	if err := os.WriteFile(servers, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	r := irpNew(t)
	var out, errOut bytes.Buffer
	args := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", sampleDir + "source.json", "-mapping", sampleDir + "mapping.json",
		"-input", "ds_racks=" + sampleDir + "sample/racks.csv", "-input", "ds_servers=" + servers}
	if code := execute(args, &out, &errOut, r.d); code != exitOK {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	for _, want := range []string{"retired_objects=0", "dataset ds_servers coverage=complete pages=1 records=2 unreadable=0 skipped=0 added=2 ", "diff object PhysicalServer added=2",
		"diff link MOUNTED_IN added=2", "problems invalid_value=1", "problem invalid_value dataset=ds_servers key=SV-1 field=power_state", "the object is made without this value"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "link_target_missing") || strings.Contains(out.String(), "missing_identity") {
		t.Errorf("a wrong status cost a row:\n%s", out.String())
	}
}

// ingestFilteredMapping writes the sample mapping with a rule that filters the rows of the servers (the operation given: in or not_in, with
// its values) in front of the feed of the servers, and gives the path of the file.
func ingestFilteredMapping(t *testing.T, dir, name, op string, values ...string) string {
	t.Helper()
	raw, err := os.ReadFile(sampleDir + "mapping.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["refinements"] = []any{map[string]any{"id": "r_servers", "input": "ds_servers", "ops": []any{map[string]any{"op": "filter", "column": "power_state", op: values}}}}
	for _, f := range m["feeds"].([]any) {
		if fm := f.(map[string]any); fm["id"] == "f_server" {
			fm["dataset"] = "r_servers"
		}
	}
	text, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, text, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// [REQ-360]
func TestIngestRunClosesTheObjectsOnlyARowThatARuleFiltersOutHeldInTheRunAndNotAfterAWait(t *testing.T) {
	dir := t.TempDir()
	keepAll := ingestFilteredMapping(t, dir, "keep.json", "not_in", "never")
	keepOn := ingestFilteredMapping(t, dir, "on.json", "in", "on")
	r := irpNew(t)
	var out, errOut bytes.Buffer
	if code := execute(r.irpArgs("-mapping", keepAll), &out, &errOut, r.d); code != exitOK {
		t.Fatalf("the first run, code %d: %s", code, errOut.String())
	}
	irpHas(t, "the first run", out.String(), "retired_objects=0", "diff object PhysicalServer added=3")
	// the rule takes the server SV-2002 (off) out: its object is closed in this run, with its link, and not after three runs and a day
	out.Reset()
	r.irpAdvance(time.Hour)
	if code := execute(r.irpArgs("-mapping", keepOn), &out, &errOut, r.d); code != exitOK {
		t.Fatalf("the run with the rule, code %d: %s", code, errOut.String())
	}
	irpHas(t, "the run with the rule", out.String(), "retired_objects=1", "diff object PhysicalServer retired=1", "diff link MOUNTED_IN retired=1", "unseen=0")
	if strings.Contains(out.String(), "link_target_missing") || strings.Contains(out.String(), "missing_identity") {
		t.Errorf("a row the rule took out is a problem:\n%s", out.String())
	}
}
