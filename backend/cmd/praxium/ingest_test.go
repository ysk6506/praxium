package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleDir = "../../internal/ingestcheck/testdata/"

func ingestArgs(extra ...string) []string {
	args := []string{"ingest", "run", "-source", sampleDir + "source.json", "-mapping", sampleDir + "mapping.json",
		"-input", "ds_racks=" + sampleDir + "sample/racks.csv", "-input", "ds_servers=" + sampleDir + "sample/servers.csv",
		"-input", "ds_hosts=" + sampleDir + "sample/hosts.jsonl", "-input", "ds_vms=" + sampleDir + "sample/vms.jsonl",
		"-input", "ds_vm_power=" + sampleDir + "sample/vm-power.csv"}
	return append(args, extra...)
}

// [REQ-269]
func TestIngestRunReadsFilesAndSecondRunChangesNothing(t *testing.T) {
	r := irpNew(t)
	var out, errOut bytes.Buffer
	if code := execute(r.irpArgs("-times", "2"), &out, &errOut, r.d); code != exitOK {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	runs := strings.Split(out.String(), "ingest run=")
	if len(runs) != 3 {
		t.Fatalf("two runs are printed:\n%s", out.String())
	}
	for _, want := range []string{"1 source=", "recompute objects=10 ", "links links=8 ", "diff object Rack added=", "dataset ds_servers coverage=complete pages=1 records=3 "} {
		if !strings.Contains(runs[1], want) {
			t.Errorf("the first run lacks %q:\n%s", want, runs[1])
		}
	}
	for _, want := range []string{"2 source=", "diff rows=0 ", "end=succeeded"} {
		if !strings.Contains(runs[2], want) {
			t.Errorf("the second run lacks %q:\n%s", want, runs[2])
		}
	}
	// the opener falls back to the environment's reader
	r.d.open = nil
	if code := execute(r.irpArgs(), &bytes.Buffer{}, &errOut, r.d); code != exitOK {
		t.Fatalf("with the environment's reader: %d: %s", code, errOut.String())
	}
}

// [REQ-269] [REQ-268]
func TestIngestRunReportsBadRows(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "servers.csv")
	data := "asset_id,serial_number,manufacturer,rack_asset_id,power_state\nSV-1,,Zorvane,RK-1001,on\nSV-2,SN-9,Zorvane,RK-1001,on\n"
	if err := os.WriteFile(bad, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	r := irpNew(t)
	var out, errOut bytes.Buffer
	args := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", sampleDir + "source.json", "-mapping", sampleDir + "mapping.json",
		"-input", "ds_racks=" + sampleDir + "sample/racks.csv", "-input", "ds_servers=" + bad}
	if code := execute(args, &out, &errOut, r.d); code != exitOK {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	for _, want := range []string{"problems missing_identity=1", "problem missing_identity dataset=ds_servers key=SV-1", "unchanged="} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output lacks %q:\n%s", want, out.String())
		}
	}
}

// [REQ-269]
func TestIngestRunRefusesWhatItCannotRun(t *testing.T) {
	r := irpNew(t)
	db := []string{"-store-dsn-file", r.dsn}
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"no subcommand", []string{"ingest"}, exitUsage},
		{"an unknown subcommand", []string{"ingest", "walk"}, exitUsage},
		{"no inputs", []string{"ingest", "run", "-source", "a", "-mapping", "b"}, exitUsage},
		{"a flag without value", []string{"ingest", "run", "-source"}, exitUsage},
		{"a bad input", []string{"ingest", "run", "-source", "a", "-mapping", "b", "-input", "nofile"}, exitUsage},
		{"a bad count", append(ingestArgs(db...), "-times", "0"), exitUsage},
		{"an unknown flag", append(ingestArgs(db...), "-x", "1"), exitUsage},
		{"no database", ingestArgs(), exitUsage},
		{"a missing source file", append([]string{"ingest", "run", "-source", "/nonexistent.json", "-mapping", sampleDir + "mapping.json", "-input", "ds_racks=x"}, db...), exitFailure},
		{"a missing mapping file", append([]string{"ingest", "run", "-source", sampleDir + "source.json", "-mapping", "/nonexistent.json", "-input", "ds_racks=x"}, db...), exitFailure},
		{"a missing input file", append([]string{"ingest", "run", "-source", sampleDir + "source.json", "-mapping", sampleDir + "mapping.json", "-input", "ds_racks=/nonexistent.csv"}, db...), exitFailure},
	}
	for _, c := range cases {
		var out, errOut bytes.Buffer
		if code := execute(c.args, &out, &errOut, r.d); code != c.want {
			t.Errorf("%s: code %d, want %d (%s)", c.name, code, c.want, errOut.String())
		}
	}
	dir := t.TempDir()
	wrong := filepath.Join(dir, "mapping.json")
	if err := os.WriteFile(wrong, []byte(`{"feeds":[{"id":"f","dataset":"ds_racks","object_type":"Nope"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	args := append([]string{"ingest", "run", "-source", sampleDir + "source.json", "-mapping", wrong, "-input", "ds_racks=" + sampleDir + "sample/racks.csv"}, db...)
	if code := execute(args, &bytes.Buffer{}, &errOut, r.d); code != exitFailure || !strings.Contains(errOut.String(), "Nope") {
		t.Errorf("a wrong mapping: code %d: %s", code, errOut.String())
	}
}

// [REQ-269] [REQ-268]
func TestIngestRunListsAtMostTwentyProblems(t *testing.T) {
	data := "asset_id,serial_number,manufacturer,rack_asset_id,power_state\n"
	for i := 0; i < 25; i++ {
		data += fmt.Sprintf("SV-X%d,,Zorvane,RK-1001,on\n", i)
	}
	bad := filepath.Join(t.TempDir(), "servers.csv")
	if err := os.WriteFile(bad, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	r := irpNew(t)
	var out, errOut bytes.Buffer
	args := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", sampleDir + "source.json", "-mapping", sampleDir + "mapping.json", "-input", "ds_servers=" + bad}
	if code := execute(args, &out, &errOut, r.d); code != exitOK {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "problems missing_identity=25") || !strings.Contains(out.String(), "... 5 more problems the records of the source have (25 in all)") {
		t.Errorf("the output:\n%s", out.String())
	}
}
