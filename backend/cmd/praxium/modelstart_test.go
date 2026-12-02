package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
	"github.com/ysk6506/praxium/backend/internal/model"
)

const (
	ledgerCSV = "asset_id,serial_number,manufacturer,power_state,management_department,introduced_year\n" +
		"SV-3001,SN-C100,Zorvane,on,Infra Team 1,2021\n" +
		"SV-3002,SN-C200,Zorvane,on,Infra Team 2,2022\n" +
		"SV-3003,SN-C300,Quillon,off,Infra Team 1,2019\n"
	ledgerSource = `{"id":"src_asset_ledger","name":"asset ledger","adapter":"file","datasets":[{"id":"ds_ledger","parser":"csv","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"serial_number"},{"name":"manufacturer"},{"name":"power_state"},{"name":"management_department"},{"name":"introduced_year"}]}]}`
	// ledgerMapping reads the department and the year into organization properties. %s is the name of the first one.
	ledgerMapping = `{"feeds":[{"id":"f_server","dataset":"ds_ledger","object_type":"PhysicalServer","creates_objects":true,"retires_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"serial_number","column":"serial_number"},
	    {"attribute":"power_state","column":"power_state"},{"attribute":"%s","column":"management_department"},{"attribute":"org.introduced_year","column":"introduced_year"}],
	  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial_number"}],"priority":1}]}]}`
)

// ledgerFiles are the asset ledger, its source definition and a mapping that names the department attribute as given.
type ledgerFiles struct{ csv, source, mapping string }

func writeLedger(t *testing.T, departmentAttribute string) ledgerFiles {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	return ledgerFiles{csv: write("ledger.csv", ledgerCSV), source: write("source.json", ledgerSource),
		mapping: write("mapping.json", strings.Replace(ledgerMapping, "%s", departmentAttribute, 1))}
}

// ingestLedger is `praxium ingest run -data-dir` of the ledger.
func ingestLedger(t *testing.T, d wiring, dir string, l ledgerFiles) (code int, out, errOut string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code = execute([]string{"ingest", "run", "-data-dir", dir, "-source", l.source, "-mapping", l.mapping, "-input", "ds_ledger=" + l.csv}, &stdout, &stderr, d)
	return code, stdout.String(), stderr.String()
}

// [REQ-373] [REQ-371]
func TestOrgPropertiesGoFromTheFileThroughIngestionToQueriesAndSurviveARestart(t *testing.T) {
	// The first closed beta takes the standard model only (ADR-0139): the organization properties are stored and their mapping compiles, and
	// then the run and local refuse the model before a file is read, and nothing is stored in the database. The way through ingestion to
	// queries and a restart comes back when a KG in the database takes organization properties.
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	if code, out, errOut := modelCmd(t, d, "show", "-data-dir", dir); code != exitOK || !strings.Contains(out, "org.management_department") || !strings.Contains(out, "org.introduced_year") {
		t.Fatalf("the organization properties are stored: %d\n%s%s", code, out, errOut)
	}
	ledger := writeLedger(t, "org.management_department")
	db := irpNew(t).dsn
	for round := 1; round <= 2; round++ {
		if code, out, errOut := ingestLedgerInto(t, d, db, dir, ledger); !irpNotStandard(code, out, errOut) {
			t.Fatalf("round %d: the ledger with its own columns is refused for the model: %d\n%s%s", round, code, out, errOut)
		}
	}
	if code, out, errOut := irpLocalOn(t, d, "-store-dsn-file", db, "-data-dir", dir); !irpNotStandard(code, out, errOut) {
		t.Fatalf("local on the folder is refused for the model: %d\n%s%s", code, out, errOut)
	}
	if code, out, errOut := irpLocalOn(t, d, "-store-dsn-file", db); code != exitFailure || !strings.Contains(errOut, "holds no KG main") {
		t.Fatalf("the refused runs stored no KG: %d\n%s%s", code, out, errOut)
	}
}

// [REQ-370]
func TestARenamedOrgPropertyKeepsItsOldNameInMappingsAndADeprecatedOneIsRefused(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	_, exported, _ := modelCmd(t, d, "export", "-data-dir", dir)
	renamed := strings.Replace(exported, `"org.management_department"`, `"org.owning_department"`, 1)
	if code, out, errOut := modelCmd(t, d, "apply", "-file", writeModelFile(t, renamed), "-data-dir", dir); code != exitOK {
		t.Fatalf("rename: %d %s%s", code, out, errOut)
	}
	// The mappings compile with either name; the run is then refused for the model alone, as the first closed beta takes the standard model
	// only (ADR-0139). A mapping that did not compile would be refused with a definition error first.
	db := irpNew(t).dsn
	if code, out, errOut := ingestLedgerInto(t, d, db, dir, writeLedger(t, "org.management_department")); !irpNotStandard(code, out, errOut) || strings.Contains(errOut, "no attribute") {
		t.Fatalf("a mapping that still has the old name goes on compiling: %d %s%s", code, out, errOut)
	}
	if code, out, errOut := ingestLedgerInto(t, d, db, dir, writeLedger(t, "org.owning_department")); !irpNotStandard(code, out, errOut) || strings.Contains(errOut, "no attribute") {
		t.Fatalf("and the new name compiles: %d %s%s", code, out, errOut)
	}
	retired := strings.Replace(renamed, `"value_type": "integer"`, `"value_type": "integer", "status": "deprecated"`, 1)
	if code, out, errOut := modelCmd(t, d, "apply", "-file", writeModelFile(t, retired), "-data-dir", dir); code != exitOK {
		t.Fatalf("deprecate: %d %s%s", code, out, errOut)
	}
	code, out, errOut := ingestLedger(t, d, dir, writeLedger(t, "org.owning_department"))
	if code != exitFailure || !strings.Contains(errOut, "org.introduced_year is deprecated") || !strings.Contains(errOut, "remove it from the mapping") {
		t.Fatalf("a mapping onto a deprecated attribute is a definition error: %d %s%s", code, out, errOut)
	}
}

// [REQ-369]
func TestStartsWithoutDefinitionsAreAsBeforeAndNothingIsWrittenForThem(t *testing.T) {
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	l := writeLedger(t, "management_department")
	code, out, errOut := ingestLedger(t, d, dir, l)
	if code != exitFailure || !strings.Contains(errOut, `no attribute "management_department"`) {
		t.Fatalf("without definitions the standard model alone is used, and it has no such attribute: %d %s%s", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, definitionsfile.FileName)); err == nil {
		t.Fatalf("reading definitions must never create the file")
	}
	if code, out, errOut = ingestLedger(t, d, dir, writeLedger(t, "org.management_department")); code != exitFailure || !strings.Contains(errOut, `no attribute "org.management_department"`) {
		t.Fatalf("the standard model alone: %d %s%s", code, out, errOut)
	}
}

// [REQ-370]
func TestAnOrgPropertyNamedWithoutItsPrefixIsPointedTo(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	code, out, errOut := ingestLedger(t, d, dir, writeLedger(t, "management_department"))
	if code != exitFailure || !strings.Contains(errOut, `no attribute "management_department"`) || !strings.Contains(errOut, "org.management_department") ||
		!strings.Contains(errOut, "write that") {
		t.Fatalf("the hint names the organization property: %d %s%s", code, out, errOut)
	}
}

// [REQ-369]
func TestTheFileAndPostgresStoresReadDefinitions(t *testing.T) {
	for store, want := range map[string]string{storeMemory: "", storePostgres: "data", storeFile: "data"} {
		if got := modelFolder(serveOptions{store: store, storeDataDir: "data"}); got != want {
			t.Errorf("-store %s reads the definitions of %q, want %q", store, got, want)
		}
	}
	if got := modelFolder(serveOptions{store: storePostgres}); got != "" {
		t.Errorf("a PostgreSQL server without a folder reads the definitions of %q", got)
	}
}

// putOverlay stores an overlay body, as stored definitions that came from somewhere else could be.
func putOverlay(t *testing.T, d wiring, dir, target, body string) {
	t.Helper()
	disk, err := openDefinitionsDisk(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	store, err := definitionsfile.Open(disk)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := definitions.New(definitions.Config{Store: store, Clock: d.clock, IDs: d.ids})
	if err != nil {
		t.Fatal(err)
	}
	head, _, err := svc.Head(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Apply(context.Background(), definitions.ApplyInput{ExpectHead: head.No, Actor: definitions.Actor{ID: "test"}, Changes: []definitions.Change{
		{ItemID: "ov." + target, Kind: model.OverlayKind, Name: target, SchemaVersion: 1, Body: []byte(body)}}})
	if err != nil {
		t.Fatal(err)
	}
}

// startAttempts are the three ways to start that read a data folder, as command lines for a folder.
func startAttempts(t *testing.T, dir, dsn string) map[string][]string {
	t.Helper()
	l := writeLedger(t, "org.management_department")
	return map[string][]string{
		"ingest run": {"ingest", "run", "-store-dsn-file", dsn, "-data-dir", dir, "-source", l.source, "-mapping", l.mapping, "-input", "ds_ledger=" + l.csv},
		"local":      {"local", "-store-dsn-file", dsn, "-data-dir", dir, "-addr", "127.0.0.1:0"},
		"api serve":  {"api", "serve", "-mode", "development", "-dev-token-file", "/dev-token", "-addr", "127.0.0.1:0", "-store", "file", "-store-data-dir", dir},
	}
}

// [REQ-369]
func TestAllThreeStartsRefuseDefinitionsThatCannotBeUsedAndSayHowToGoOn(t *testing.T) {
	d, _, stop := apiDeps(map[string]string{"/dev-token": "dev-token-not-a-secret\n"}, nil)
	defer stop()
	d.open = systemOpen
	db, mapped := irpNew(t), d.env.ReadFile
	d.env.ReadFile = func(path string) ([]byte, error) {
		if path == db.dsn {
			return os.ReadFile(path)
		}
		return mapped(path)
	}
	const noTarget = `{"schema_version":1,"kind":"type_overlay","target":{"kind":"object_type","id":"ot.no_such_type"},"properties":[
	  {"id":"pr.org.no_such_type.x","attr_no":100000,"name":"org.x","value_type":"vt.string","change_class":"slow"}]}`
	for name, prepare := range map[string]func(dir string){
		"a file that is damaged": func(dir string) {
			if err := os.WriteFile(filepath.Join(dir, definitionsfile.FileName), []byte(`{"format":"praxium-definitions","vers`), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"an overlay with no target": func(dir string) { putOverlay(t, d, dir, "ot.no_such_type", noTarget) },
	} {
		for command := range startAttempts(t, "unused", db.dsn) {
			dir := filepath.Join(t.TempDir(), "data")
			if err := os.MkdirAll(dir, 0o750); err != nil {
				t.Fatal(err)
			}
			prepare(dir)
			var stdout, stderr bytes.Buffer
			own := d // a context of its own: the last start ended the one of the wiring
			own.signals = func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }
			code := execute(startAttempts(t, dir, db.dsn)[command], &stdout, &stderr, own)
			if code != exitFailure || !strings.Contains(stderr.String(), "cannot start") || !strings.Contains(stderr.String(), "praxium model show -data-dir "+dir) ||
				!strings.Contains(stderr.String(), "move definitions.json away") {
				t.Errorf("%s with %s: %d\n%s%s", command, name, code, stdout.String(), stderr.String())
			}
		}
	}
}
