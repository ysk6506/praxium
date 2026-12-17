package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of `praxium ingest run` on the new flow and PostgreSQL (ADR-0139). Every helper starts with irp, so that none meets a name of
// another test file of this folder.

// irpRig is a database of the test and the wiring of the commands that read into it.
type irpRig struct {
	t   *testing.T
	d   wiring
	dsn string
}

// irpNew is a migrated database of its own and a wiring that reads files from the disk, names the computer irp-host and opens the store
// without the query schema.
func irpNew(t *testing.T) *irpRig {
	t.Helper()
	pgconn.TestInParallel(t)
	d, _, stop := apiDeps(nil, nil)
	t.Cleanup(stop)
	d.open = systemOpen
	d.env.ReadFile = os.ReadFile
	d.hostname = func() (string, error) { return "irp-host", nil }
	models, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	if err != nil {
		t.Fatal(err)
	}
	d.pgModels = models
	return &irpRig{t: t, d: d, dsn: dsnFile(t, pgconn.NewMigratedTestDatabase(t))}
}

// irpExec runs a command line with the wiring of the rig.
func (r *irpRig) irpExec(args ...string) (int, string, string) {
	r.t.Helper()
	var out, errOut bytes.Buffer
	code := execute(args, &out, &errOut, r.d)
	return code, out.String(), errOut.String()
}

// irpArgs is ingest run of the example of the sample folder into the rig's database, with more flags.
func (r *irpRig) irpArgs(extra ...string) []string {
	return append(ingestArgs("-store-dsn-file", r.dsn), extra...)
}

// irpAdvance moves the clock of the commands on.
func (r *irpRig) irpAdvance(d time.Duration) {
	r.t.Helper()
	c, ok := r.d.clock.(*kernel.ManualClock)
	if !ok {
		r.t.Fatal("the clock of the tests is not a manual clock")
	}
	c.Advance(d)
}

// irpHas fails the test for every text the output lacks.
func irpHas(t *testing.T, what, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, text)
		}
	}
}

// The files of the example go into a KG of PostgreSQL on the new flow: the report says what each step did, and a second run of the same
// files changes nothing. The last lines say the verdict and where the result is.
//
// [REQ-998] [REQ-269]
func TestIrpTheFilesGoIntoPostgreSQLAndASecondRunOfTheSameFilesChangesNothing(t *testing.T) {
	r := irpNew(t)
	code, out, errOut := r.irpExec(r.irpArgs("-times", "2")...)
	if code != exitOK {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	runs := strings.Split(out, "ingest run=")
	if len(runs) != 3 {
		t.Fatalf("%d runs printed:\n%s", len(runs)-1, out)
	}
	irpHas(t, "the first run", runs[1], "1 source=src_example_files kg=main end=succeeded", "recompute objects=10 ", "links links=8 ",
		"dataset ds_servers coverage=complete pages=1 records=3 ", "diff object PhysicalServer added=3")
	irpHas(t, "the second run", runs[2], "end=succeeded", "diff rows=0 ", "dataset ds_servers coverage=complete pages=1 records=3 unreadable=0 skipped=0 added=0 modified=0 unchanged=3")
	irpHas(t, "the end", runs[2], "completed without problems", "The result is in the KG main of the PostgreSQL database. Look at it with: praxium local -store-dsn-file "+r.dsn)
}

// With -json each run is one JSON object: the report under the names of ADR-0129, and the problems of the source.
//
// [REQ-998]
func TestIrpWithJSONEachRunIsOneObjectWithTheReport(t *testing.T) {
	r := irpNew(t)
	code, out, errOut := r.irpExec(r.irpArgs("-json")...)
	if code != exitOK || strings.Count(out, "\n") != 1 {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	var got struct {
		Run      string           `json:"run"`
		KG       string           `json:"kg"`
		KGAlias  *string          `json:"kg_alias"`
		Stage    string           `json:"stage"`
		Report   ingest.RunReport `json:"report"`
		Problems []any            `json:"problems"`
		Guard    []any            `json:"guard"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	// the KG is named as the REST answers name it: by its id, with the alias beside it, and not by the word the flag used
	if !strings.HasPrefix(got.KG, "kg-") || got.KGAlias == nil || *got.KGAlias != "main" {
		t.Fatalf("the KG of the report: %q %v", got.KG, got.KGAlias)
	}
	if got.Run != "R-000001" || got.Stage != "succeeded" || got.Report.Recompute.Objects != 10 || got.Report.Links.Links != 8 || got.Problems == nil || got.Guard == nil {
		t.Fatalf("%+v", got)
	}
}

// The problems of a run are counted by kind, and the first twenty problems of the records of the source are listed with their kind,
// dataset, key, field and why; the rest are counted. The run finishes with exit 0, or 20 with -fail-on-problem.
//
// [REQ-998] [REQ-268]
func TestIrpProblemsAreCountedAndTheFirstTwentyAreListedWithTheirKeyAndWhy(t *testing.T) {
	data := "asset_id,serial_number,manufacturer,rack_asset_id,power_state\n"
	for i := 0; i < 25; i++ {
		data += fmt.Sprintf("SV-X%02d,,Zorvane,RK-1001,on\n", i)
	}
	bad := putFile(t, t.TempDir(), "servers.csv", []byte(data))
	r := irpNew(t)
	args := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", sampleDir + "source.json", "-mapping", sampleDir + "mapping.json", "-input", "ds_servers=" + bad}
	code, out, errOut := r.irpExec(args...)
	if code != exitOK {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	irpHas(t, "the output", out, "problems missing_identity=25", "problem missing_identity dataset=ds_servers key=SV-X00", "problem missing_identity dataset=ds_servers key=SV-X19",
		"... 5 more problems the records of the source have (25 in all)", "completed with 25 problems")
	if strings.Contains(out, "key=SV-X20") || strings.Count(out, "  problem missing_identity") != 20 {
		t.Errorf("more than twenty problems are listed:\n%s", out)
	}
	r.irpAdvance(time.Hour)
	if code, out, _ := r.irpExec(append(args, "-fail-on-problem")...); code != exitProblems || !strings.Contains(out, "completed with 25 problems") {
		t.Fatalf("-fail-on-problem: %d\n%s", code, out)
	}
}

// irpServers is a file of n servers on one rack.
func irpServers(t *testing.T, n int) string {
	t.Helper()
	data := "asset_id,serial_number,manufacturer,rack_asset_id,power_state\n"
	for i := 0; i < n; i++ {
		data += fmt.Sprintf("SV-M%02d,SN-M%02d,Zorvane,RK-1001,on\n", i, i)
	}
	return putFile(t, t.TempDir(), fmt.Sprintf("servers-%d.csv", n), []byte(data))
}

// A run that would close many objects of a type is stopped before it applies anything, with the reason and its numbers, and exit 1; the
// same run with -accept mass_loss applies. Rows go away only after three complete runs that do not show them and a day.
//
// [REQ-998] [REQ-993]
func TestIrpAMassLossStopsTheRunAndAcceptLetsItApply(t *testing.T) {
	r := irpNew(t)
	run := func(file string, extra ...string) (int, string, string) {
		return r.irpExec(append([]string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", sampleDir + "source.json", "-mapping", sampleDir + "mapping.json",
			"-input", "ds_servers=" + file}, extra...)...)
	}
	if code, out, errOut := run(irpServers(t, 10)); code != exitOK || !strings.Contains(out, "diff object PhysicalServer added=10") {
		t.Fatalf("the first run: %d %s\n%s", code, errOut, out)
	}
	few := irpServers(t, 2)
	for i := 0; i < 3; i++ {
		r.irpAdvance(2 * time.Hour)
		if code, out, errOut := run(few); code != exitOK || !strings.Contains(out, "retired_objects=0") {
			t.Fatalf("run %d without the rows: %d %s\n%s", i+2, code, errOut, out)
		}
	}
	r.irpAdvance(24 * time.Hour)
	code, out, errOut := run(few)
	if code != exitFailure || !strings.Contains(out, "end=canceled code=ingest_guard_stop") || !strings.Contains(out, "guard mass_loss stop=true type=PhysicalServer closed=8 live=10") ||
		!strings.Contains(errOut, "run again with -accept mass_loss") {
		t.Fatalf("the run that closes 8 of 10 servers: %d %s\n%s", code, errOut, out)
	}
	code, out, errOut = run(few, "-accept", "mass_loss")
	if code != exitOK || !strings.Contains(out, "end=succeeded") || !strings.Contains(out, "diff object PhysicalServer retired=8") {
		t.Fatalf("the run with -accept mass_loss: %d %s\n%s", code, errOut, out)
	}
}

// A run none of whose datasets was read (a file whose header lacks a column the dataset declares, and no file for the others) is stopped
// as incomplete before it applies anything; -accept incomplete lets it end, and it changes nothing.
//
// [REQ-998] [REQ-993]
func TestIrpARunNoneOfWhoseDatasetsWasReadIsStoppedAsIncomplete(t *testing.T) {
	r := irpNew(t)
	bad := putFile(t, t.TempDir(), "racks.csv", []byte("asset_id,rack_name\nRK-1,a\n"))
	args := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", sampleDir + "source.json", "-mapping", sampleDir + "mapping.json", "-input", "ds_racks=" + bad}
	code, out, errOut := r.irpExec(args...)
	if code != exitFailure || !strings.Contains(out, "guard incomplete stop=true datasets=5 left_out=5") || !strings.Contains(errOut, "-accept incomplete") {
		t.Fatalf("%d %s\n%s", code, errOut, out)
	}
	if code, out, errOut = r.irpExec(append(args, "-accept", "incomplete")...); code != exitOK || !strings.Contains(out, "diff rows=0 ") {
		t.Fatalf("with -accept incomplete: %d %s\n%s", code, errOut, out)
	}
}

// A dataset of an Excel workbook is refused before anything is read or opened; an -accept that is not a reason of the safeguards, and a
// command line without -store-dsn-file, are usage errors.
//
// [REQ-998] [REQ-493]
func TestIrpAWorkbookIsRefusedBeforeAnythingIsReadAndTheCommandLineNeedsTheDatabase(t *testing.T) {
	book := "../../internal/ingestcheck/samples-xlsx/"
	code, _, errOut := cmdRun(t, "ingest", "run", "-store-dsn-file", "/nowhere/dsn", "-source", book+"source.json", "-mapping", book+"mapping.json", "-input", "ds_racks=x.xlsx")
	if code != exitFailure || !strings.Contains(errOut, "which this version does not ingest") || !strings.Contains(errOut, "CSV UTF-8") {
		t.Fatalf("a workbook: %d %s", code, errOut)
	}
	if code, _, errOut = cmdRun(t, ingestArgs("-accept", "bogus")...); code != exitUsage || !strings.Contains(errOut, `"bogus" is not a reason`) {
		t.Fatalf("-accept bogus: %d %s", code, errOut)
	}
	if code, _, errOut = cmdRun(t, ingestArgs()...); code != exitUsage || !strings.Contains(errOut, "ingest run needs -store-dsn-file") {
		t.Fatalf("no -store-dsn-file: %d %s", code, errOut)
	}
}

// A connection string file that is not there, and a database that cannot be reached, end the command with a sentence that holds no part
// of the connection string.
//
// [REQ-998]
func TestIrpADatabaseThatCannotBeReachedIsSaidWithoutTheConnectionString(t *testing.T) {
	d, _, stop := apiDeps(nil, nil)
	defer stop()
	d.open, d.env.ReadFile = systemOpen, os.ReadFile
	var out, errOut bytes.Buffer
	if code := execute(ingestArgs("-store-dsn-file", "/nowhere/dsn"), &out, &errOut, d); code != exitFailure || !strings.Contains(errOut.String(), "cannot read the DSN file") {
		t.Fatalf("no file: %d %s", code, errOut.String())
	}
	errOut.Reset()
	dsn := dsnFile(t, "host=127.0.0.1 port=1 dbname=irp user=irp password=irp-not-a-real-password sslmode=disable connect_timeout=2")
	code := execute(ingestArgs("-store-dsn-file", dsn), &out, &errOut, d)
	if code != exitFailure || errOut.Len() == 0 || strings.Contains(errOut.String()+out.String(), "irp-not-a-real-password") || strings.Contains(errOut.String(), "dbname=irp") {
		t.Fatalf("a database that cannot be reached: %d %s", code, errOut.String())
	}
}

// irpCutOpen is an opener of the files that ends the context of the command when a file of a dataset (not a definition) is opened the
// second time, by the run after the check of its first page, as Ctrl-C does while the run receives.
func irpCutOpen(cancel context.CancelFunc) func(string) (io.ReadCloser, error) {
	var mu sync.Mutex
	opened := map[string]bool{}
	return func(p string) (io.ReadCloser, error) {
		mu.Lock()
		again := opened[p]
		opened[p] = true
		mu.Unlock()
		if again && !strings.HasSuffix(p, ".json") {
			cancel()
		}
		return systemOpen(p)
	}
}

// A run stopped by Ctrl-C is left where it is (exit 1, and the command says so), and the same command on the same computer goes on with
// it; on another computer it is refused until its lease runs out.
//
// [REQ-998] [REQ-990]
func TestIrpARunLeftByCtrlCIsTakenOverByTheSameCommandOnTheSameComputerOnly(t *testing.T) {
	r := irpNew(t)
	cut := r.d
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cut.signals = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	cut.open = irpCutOpen(cancel)
	var out, errOut bytes.Buffer
	if code := execute(r.irpArgs(), &out, &errOut, cut); code != exitFailure || !strings.Contains(out.String(), "end=left (shutdown)") ||
		!strings.Contains(errOut.String(), "run the same command again on this computer to go on with it") {
		t.Fatalf("the run cut by Ctrl-C: %d %s\n%s", code, errOut.String(), out.String())
	}
	other := r.d
	other.hostname = func() (string, error) { return "irp-other", nil }
	out.Reset()
	errOut.Reset()
	if code := execute(r.irpArgs(), &out, &errOut, other); code != exitFailure || !strings.Contains(errOut.String(), "held by a server or by praxium ingest run on another computer") {
		t.Fatalf("another computer: %d %s\n%s", code, errOut.String(), out.String())
	}
	code, got, gotErr := r.irpExec(r.irpArgs()...)
	if code != exitOK || !strings.Contains(got, "note: going on with the run R-000001 of source src_example_files") || !strings.Contains(got, "ingest run=R-000001 ") ||
		!strings.Contains(got, "recompute objects=10 ") {
		t.Fatalf("the same command again: %d %s\n%s", code, gotErr, got)
	}
}

// ingestLedgerInto is `praxium ingest run -data-dir` of the ledger into the database of the connection string file dsn, with a wiring
// that reads that file and opens the store as the tests make their databases.
func ingestLedgerInto(t *testing.T, d wiring, dsn, dir string, l ledgerFiles) (code int, out, errOut string) {
	t.Helper()
	localReads(t, &d)
	var stdout, stderr bytes.Buffer
	code = execute([]string{"ingest", "run", "-store-dsn-file", dsn, "-data-dir", dir, "-source", l.source, "-mapping", l.mapping, "-input", "ds_ledger=" + l.csv},
		&stdout, &stderr, d)
	return code, stdout.String(), stderr.String()
}

// irpOtherSource is a source of its own id with the racks of the example.
const irpOtherSource = `{"id":"src_irp_other","name":"other","adapter":"file","datasets":[
 {"id":"ds_racks","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"rack_name"},{"name":"total_u"}]}]}`

const irpOtherMapping = `{"feeds":[{"id":"f_other_rack","dataset":"ds_racks","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_name"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"asset_id"}],"priority":1}]}]}`

// With -data-dir the two documents are stored in the definition store of the folder first, as ingest import stores them, and the run
// computes with every source stored there. Without it, a KG that has a source whose definitions the command does not have is refused. A
// folder that holds the state of an older ingest run is told about and not read.
//
// [REQ-998] [REQ-476]
func TestIrpWithADataDirTheDocumentsAreStoredAndAKGOfOtherSourcesNeedsTheFolder(t *testing.T) {
	r := irpNew(t)
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, ingest.StateFileName), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := r.irpExec(r.irpArgs("-data-dir", folder)...)
	if code != exitOK || !strings.Contains(out, "stored D-1") || !strings.Contains(out, "holds the KG and the ingestion state of an older praxium ingest run") ||
		!strings.Contains(out, "end=succeeded") {
		t.Fatalf("with -data-dir: %d %s\n%s", code, errOut, out)
	}
	dir := t.TempDir()
	src, mp := putFile(t, dir, "source.json", []byte(irpOtherSource)), putFile(t, dir, "mapping.json", []byte(irpOtherMapping))
	racks := sampleDir + "sample/racks.csv"
	alone := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", src, "-mapping", mp, "-input", "ds_racks=" + racks}
	if code, _, errOut = r.irpExec(alone...); code != exitFailure || !strings.Contains(errOut, "has the sources src_example_files besides") {
		t.Fatalf("another source without the folder: %d %s", code, errOut)
	}
	r.irpAdvance(time.Hour)
	if code, out, errOut = r.irpExec(append(alone, "-data-dir", folder)...); code != exitOK || !strings.Contains(out, "stored D-2") || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("another source with the folder: %d %s\n%s", code, errOut, out)
	}
}

// The ingestion state is in the tables of PostgreSQL and nowhere in the data folder: after a run with -data-dir the folder holds the
// definitions and no state file, and the state of the source, its datasets and the run are rows of the database, which a second run of
// the same files reads (every record unchanged).
//
// [REQ-413] [REQ-493]
func TestIrpTheStateOfTheIngestionIsInThePostgreSQLTablesAndNoStateFileIsMadeInTheDataFolder(t *testing.T) {
	r := irpNew(t)
	folder := t.TempDir()
	if code, out, errOut := r.irpExec(r.irpArgs("-data-dir", folder)...); code != exitOK || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("the first run: %d %s\n%s", code, errOut, out)
	}
	r.irpAdvance(time.Hour)
	code, out, errOut := r.irpExec(r.irpArgs("-data-dir", folder)...)
	if code != exitOK || !strings.Contains(out, "diff rows=0 ") || !strings.Contains(out, "unchanged=3") {
		t.Fatalf("the second run: %d %s\n%s", code, errOut, out)
	}
	var files []string
	if err := filepath.WalkDir(folder, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, strings.ToLower(d.Name()))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("the data folder holds nothing: the definitions were not stored")
	}
	for _, name := range files {
		if strings.Contains(name, "state") || name == ingest.StateFileName || strings.HasSuffix(name, ".tmp") {
			t.Errorf("the data folder holds %s, which looks like a file of ingestion state", name)
		}
	}
	dsn, err := os.ReadFile(r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("postgres", strings.TrimSpace(string(dsn)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for table, want := range map[string]int{"source_state": 1, "source_dataset": 1, "sync_run": 2} {
		var n int
		if err := db.QueryRowContext(context.Background(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n < want {
			t.Errorf("the table %s has %d rows, the state of two runs needs at least %d", table, n, want)
		}
	}
}
