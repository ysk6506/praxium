package main

import (
	"bytes"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// rvtIngestInto is ingest run -data-dir of the ledger into the database of a connection string file, with the store's own
// model provider: the KG gets its query schema, as on a server.
func rvtIngestInto(t *testing.T, d wiring, dsn, dir string, l ledgerFiles) (code int, out, errOut string) {
	t.Helper()
	d.env.ReadFile, d.pgModels = os.ReadFile, nil
	var stdout, stderr bytes.Buffer
	code = execute([]string{"ingest", "run", "-store-dsn-file", dsn, "-data-dir", dir, "-source", l.source, "-mapping", l.mapping, "-input", "ds_ledger=" + l.csv},
		&stdout, &stderr, d)
	return code, stdout.String(), stderr.String()
}

// rvtStartLocal is startLocal with the store's own model provider, so the server keeps the query schema of the KG.
func rvtStartLocal(t *testing.T, dsn string, flags ...string) *localRun {
	t.Helper()
	d, listeners, stop := apiDeps(nil, nil)
	d.webBuilt = func() bool { return true }
	d.env.ReadFile = os.ReadFile
	stderr, stderrText := logFile(t)
	stdout, stdoutText := logFile(t)
	r := &localRun{demoRun{t: t, d: d, out: stdoutText, stderr: stderrText, stop: stop, done: make(chan int, 1)}}
	go func() {
		r.done <- execute(append([]string{"local", "-addr", "127.0.0.1:0", "-store-dsn-file", dsn}, flags...), stdout, stderr, d)
	}()
	select {
	case ln := <-listeners:
		r.base = "http://" + ln.Addr().String()
	case code := <-r.done:
		t.Fatalf("local ended with %d: %s %s", code, stdoutText(), stderrText())
	case <-time.After(60 * time.Second):
		t.Fatalf("local did not listen: %s", stderrText())
	}
	for i := 0; !strings.Contains(stdoutText(), "Ctrl+C"); i++ {
		if i > 6000 {
			t.Fatalf("local never said it was ready: %s / %s", stdoutText(), stderrText())
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.token = tokenOf(stdoutText())
	t.Cleanup(func() { r.stop() })
	return r
}

// rvtDB opens the database of a file of a connection string.
func rvtDB(t *testing.T, dsnFile string) *sql.DB {
	t.Helper()
	raw, err := os.ReadFile(dsnFile)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("postgres", strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// rvtTypeView reads the open query schema of the KG main: whether the view of the physical server has the column of the year,
// and the department and the year (as text, empty without the column) of the server of the asset id.
func rvtTypeView(t *testing.T, db *sql.DB, asset string) (hasYear bool, dept, year string) {
	t.Helper()
	var kgNo int64
	if err := db.QueryRow(`SELECT kg_no FROM kg_catalog WHERE name = 'main'`).Scan(&kgNo); err != nil {
		t.Fatal(err)
	}
	schema := pgschema.QuerySchemaName(kgNo, model.SensitivityOpen, false)
	view := pgschema.Qualified(schema, pgschema.TypeViewName("PhysicalServer"))
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = $1 AND table_name = $2 AND column_name = 'org.introduced_year')`,
		schema, pgschema.TypeViewName("PhysicalServer")).Scan(&hasYear); err != nil {
		t.Fatal(err)
	}
	cols := `"org.management_department"`
	if hasYear {
		cols += `, "org.introduced_year"::text`
	} else {
		cols += `, ''`
	}
	if err := db.QueryRow(`SELECT `+cols+` FROM `+view+` WHERE name = $1`, asset).Scan(&dept, &year); err != nil {
		t.Fatalf("the type view: %v", err)
	}
	return hasYear, dept, year
}

// rvtAttributeView reads the value of an attribute of the server of the asset id from the common view attribute and from the
// detail of the object, as text ("" when there is none).
func rvtAttributeView(t *testing.T, db *sql.DB, asset, attr string) (fromView, fromDetail string) {
	t.Helper()
	var kgNo int64
	if err := db.QueryRow(`SELECT kg_no FROM kg_catalog WHERE name = 'main'`).Scan(&kgNo); err != nil {
		t.Fatal(err)
	}
	schema := pgschema.QuerySchemaName(kgNo, model.SensitivityOpen, false)
	view := pgschema.Qualified(schema, pgschema.TypeViewName("PhysicalServer"))
	var id int64
	if err := db.QueryRow(`SELECT id FROM `+view+` WHERE name = $1`, asset).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var v, d sql.NullString
	if err := db.QueryRow(`SELECT value::text FROM `+pgschema.Qualified(schema, pgschema.ViewAttribute)+` WHERE id = $1 AND name = $2`, id, attr).Scan(&v); err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT (`+pgschema.Qualified(schema, pgschema.FuncObjectDetail)+`($1)->'attributes'->$2->'v')::text`, id, attr).Scan(&d); err != nil {
		t.Fatal(err)
	}
	return v.String, d.String
}

// rvtLedgerWithoutYear is the ledger's mapping without the year: a mapping that no longer fills the property to retire.
func rvtLedgerWithoutYear(t *testing.T) ledgerFiles {
	t.Helper()
	l := writeLedger(t, "org.management_department")
	text, err := os.ReadFile(l.mapping)
	if err != nil {
		t.Fatal(err)
	}
	cut := strings.Replace(string(text), `,{"attribute":"org.introduced_year","column":"introduced_year"}`, "", 1)
	if cut == string(text) {
		t.Fatal("the mapping of the ledger has no year to take out")
	}
	if err := os.WriteFile(l.mapping, []byte(cut), 0o600); err != nil {
		t.Fatal(err)
	}
	return l
}

// [REQ-812] [REQ-795]
// End to end on PostgreSQL: organization properties go through ingestion into a KG and its query schema; the year is then
// deprecated (its mapping changed first). The server that starts with that set follows it: the view of the type has the
// department with its values and no column of the year, while the common view attribute and the detail of the object keep
// the year's value; REST marks the value deprecated, refuses a filter on it with the reason, and the type says so.
func TestRvtADeprecatedPropertyKeepsItsValuesOutOfTheTypeViewAndTheFilters(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	dsn := irpNew(t).dsn
	if code, out, errOut := rvtIngestInto(t, d, dsn, dir, writeLedger(t, "org.management_department")); code != exitOK || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("the ingestion: %d %s%s", code, out, errOut)
	}
	db := rvtDB(t, dsn)
	if hasYear, dept, year := rvtTypeView(t, db, "SV-3002"); !hasYear || dept != "Infra Team 2" || year != "2022" {
		t.Fatalf("the type view before: %v %q %q", hasYear, dept, year)
	}
	l := rvtLedgerWithoutYear(t)
	if code, out, errOut := impRun(t, d, "-data-dir", dir, "-source", l.source, "-mapping", l.mapping); code != exitOK {
		t.Fatalf("the mapping without the year: %d %s%s", code, out, errOut)
	}
	retired := strings.Replace(orgModel, `{"name": "org.introduced_year", "value_type": "integer"}`, `{"name": "org.introduced_year", "value_type": "integer", "status": "deprecated"}`, 1)
	rvtApply(t, d, dir, writeModelFile(t, retired))
	r := rvtStartLocal(t, dsn, "-data-dir", dir)
	hasYear, dept, year := rvtTypeView(t, db, "SV-3002")
	if hasYear || dept != "Infra Team 2" || year != "" {
		t.Errorf("the type view after: %v %q %q", hasYear, dept, year)
	}
	if fromView, fromDetail := rvtAttributeView(t, db, "SV-3002", "org.introduced_year"); fromView != "2022" || fromDetail != "2022" {
		t.Errorf("the value stays in the view attribute and the detail: %q %q", fromView, fromDetail)
	}
	code, got := demoCLI(&r.demoRun, "query", "find", "--type", "PhysicalServer", "--attr", "org.introduced_year.equals=2022")
	if code == 0 || !strings.Contains(got, "invalid_input.filter_field_deprecated") || !strings.Contains(got, "deprecated") {
		t.Errorf("a filter on the deprecated property: %d %s", code, got)
	}
	_, shown := demoCLI(&r.demoRun, "query", "find", "--type", "PhysicalServer", "--attr", "org.management_department.equals=Infra Team 2", "--json")
	if code, got = demoCLI(&r.demoRun, "object", "get", firstObjectID(t, shown), "--json"); code != 0 || !strings.Contains(got, `"deprecated": true`) || !strings.Contains(got, "2022") {
		t.Errorf("the object shows the value marked deprecated: %d %s", code, got)
	}
	if code, got = demoCLI(&r.demoRun, "types", "get", "PhysicalServer", "--json"); code != 0 || !strings.Contains(got, `"status": "deprecated"`) {
		t.Errorf("the type says the property is deprecated: %d %s", code, got)
	}
	if code := demoStop(&r.demoRun); code != 0 {
		t.Fatalf("exit %d", code)
	}
}
