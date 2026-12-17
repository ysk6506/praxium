package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// keepRun is one `praxium ingest run` of the sample files into the database of the rig in this process; racks names the file of the
// racks dataset, so a test can take a row away.
func keepRun(t *testing.T, r *irpRig, racks string, extra ...string) (code int, out, errText string) {
	t.Helper()
	args := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", sampleDir + "source.json", "-mapping", sampleDir + "mapping.json",
		"-input", "ds_racks=" + racks, "-input", "ds_servers=" + sampleDir + "sample/servers.csv",
		"-input", "ds_hosts=" + sampleDir + "sample/hosts.jsonl", "-input", "ds_vms=" + sampleDir + "sample/vms.jsonl",
		"-input", "ds_vm_power=" + sampleDir + "sample/vm-power.csv"}
	return r.irpExec(append(args, extra...)...)
}

const keepRacks = sampleDir + "sample/racks.csv"

// keepOneRack writes the racks file with only its first rack, as a file from which a row was taken away.
func keepOneRack(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(keepRacks)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(raw), "\n")
	path := filepath.Join(t.TempDir(), "racks.csv")
	if err := os.WriteFile(path, []byte(strings.Join(lines[:2], "")), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The database keeps the KG and the record of the runs between two commands: the second goes on from the first, and a row that stays
// away is counted from one command to the next and retired only after three complete runs and a day.
//
// [REQ-291]
func TestIngestDataDirKeepsTheKGAndTheStateAcrossRuns(t *testing.T) {
	r := irpNew(t)
	code, out, errText := keepRun(t, r, keepRacks)
	if code != exitOK || !strings.Contains(out, "diff object Rack added=") || !strings.Contains(out, "The result is in the KG main of the PostgreSQL database") {
		t.Fatalf("the first run: %d\n%s%s", code, out, errText)
	}
	if code, out, _ = keepRun(t, r, keepRacks); code != exitOK || !strings.Contains(out, "ingest run=R-000002 ") || !strings.Contains(out, "diff rows=0 ") {
		t.Fatalf("the same files in a second process change nothing: %d\n%s", code, out)
	}
	one := keepOneRack(t)
	for i := 0; i < 3; i++ {
		r.irpAdvance(time.Hour)
		if code, out, _ = keepRun(t, r, one); code != exitOK || !strings.Contains(out, " unseen=1 ") || !strings.Contains(out, "retired_objects=0") {
			t.Fatalf("a row that stays away is counted, not retired, at once (run %d): %d\n%s", i+3, code, out)
		}
	}
	r.irpAdvance(25 * time.Hour)
	if code, out, _ = keepRun(t, r, one); code != exitOK || !strings.Contains(out, "retired_objects=1") || !strings.Contains(out, " deleted=1 ") {
		t.Fatalf("the rule must go on across runs and retire the row: %d\n%s", code, out)
	}
}

// With -data-dir the documents are stored in the folder first; a folder another praxium holds open is refused, with what to do, before
// any run.
//
// [REQ-291]
func TestIngestDataDirRefusesALockedOne(t *testing.T) {
	r := irpNew(t)
	locked := filepath.Join(t.TempDir(), "locked")
	disk, err := openDefinitionsDisk(locked, false)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := disk.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unlock() }()
	code, out, errText := keepRun(t, r, keepRacks, "-data-dir", locked)
	if code != exitFailure || !strings.Contains(errText, "is in use by another praxium") || strings.Contains(out, "ingest run=") {
		t.Fatalf("a folder another process has open must say what to do: %d %s\n%s", code, errText, out)
	}
}

// [REQ-292]
func TestIngestRunRefusesAnInputOfAnUndefinedDataset(t *testing.T) {
	d, _, stop := apiDeps(nil, nil)
	defer stop()
	d.open = systemOpen
	args := ingestArgs("-input", "ds_nope="+sampleDir+"sample/racks.csv")
	var out, errOut bytes.Buffer
	code := execute(args, &out, &errOut, d)
	text := errOut.String()
	for _, want := range []string{`dataset "ds_nope"`, "src_example_files", "ds_racks, ds_servers, ds_hosts, ds_vms, ds_vm_power", "For details: praxium ingest run --help"} {
		if !strings.Contains(text, want) {
			t.Errorf("the error must say %q: %s", want, text)
		}
	}
	if code != exitUsage || out.Len() != 0 || strings.Count(text, "\n") > 4 {
		t.Fatalf("an undefined dataset is a short usage error, got %d (%d lines) %s", code, strings.Count(text, "\n"), out.String())
	}
}

// [REQ-292]
func TestIngestRunSaysWhatItDidNotCollectAndWhetherItKeptTheResult(t *testing.T) {
	r := irpNew(t)
	args := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", sampleDir + "source.json", "-mapping", sampleDir + "mapping.json", "-input", "ds_racks=" + sampleDir + "sample/racks.csv"}
	code, out, errOut := r.irpExec(args...)
	if code != exitOK {
		t.Fatalf("%d %s", code, errOut)
	}
	for _, want := range []string{"note: dataset ds_servers has no -input", "completed without problems", "The result is in the KG main of the PostgreSQL database. Look at it with: praxium local -store-dsn-file " + r.dsn} {
		if !strings.Contains(out, want) {
			t.Errorf("the output must say %q:\n%s", want, out)
		}
	}
}

// [REQ-292]
func TestIngestRunExitCodesAndTheLastLine(t *testing.T) {
	data := "asset_id,serial_number,manufacturer,rack_asset_id,power_state\nSV-1,,Zorvane,RK-1001,on\nSV-2,SN-9,Zorvane,RK-1001,on\n"
	bad := filepath.Join(t.TempDir(), "servers.csv")
	if err := os.WriteFile(bad, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	r := irpNew(t)
	args := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", sampleDir + "source.json", "-mapping", sampleDir + "mapping.json", "-input", "ds_servers=" + bad}
	code, out, _ := r.irpExec(args...)
	if code != exitOK {
		t.Fatalf("problems that were set aside do not fail the run by default: %d", code)
	}
	if !strings.Contains(out, `completed with 2 problems (see "problem" lines above)`) {
		t.Fatalf("the verdict must be a line of its own:\n%s", out)
	}
	r.irpAdvance(time.Hour)
	if code, out, _ = r.irpExec(append(args, "-fail-on-problem")...); code != exitProblems || exitProblems == exitFailure || exitProblems == exitUsage {
		t.Fatalf("-fail-on-problem has its own exit code, got %d\n%s", code, out)
	}
	if !strings.Contains(out, "completed with 2 problems") {
		t.Fatalf("the report is printed before the code is returned:\n%s", out)
	}
	clean := irpNew(t)
	if code, out, _ := clean.irpExec(clean.irpArgs("-fail-on-problem")...); code != exitOK {
		t.Fatalf("-fail-on-problem with no problem is 0, got %d\n%s", code, out)
	}
}

// [REQ-292]
func TestIngestRunHelpExplainsTheOutputAndTheExitCodes(t *testing.T) {
	d, _, stop := apiDeps(nil, nil)
	defer stop()
	var out, errOut bytes.Buffer
	if code := execute([]string{"ingest", "run", "--help"}, &out, &errOut, d); code != exitOK || errOut.Len() != 0 {
		t.Fatalf("%d %s", code, errOut.String())
	}
	for _, want := range []string{"coverage", "recompute_retiring_all", "unseen", "retired_objects", "Exit codes", "-fail-on-problem", "-store-dsn-file", "-accept",
		"-data-dir", "(default", "example:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the help must say %q:\n%s", want, out.String())
		}
	}
}

// [REQ-292]
func TestIngestVerdictLineIsGrammatical(t *testing.T) {
	var out bytes.Buffer
	printEnd(&out, 1, ingestFlags{kg: "main", dsnFile: "db.dsn"})
	printEnd(&out, 0, ingestFlags{kg: "main", dsnFile: "db.dsn"})
	for _, want := range []string{`completed with 1 problem (see "problem" lines above)`, "completed without problems", "in the KG main of the PostgreSQL database. Look at it with: praxium local -store-dsn-file db.dsn"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q:\n%s", want, out.String())
		}
	}
}
