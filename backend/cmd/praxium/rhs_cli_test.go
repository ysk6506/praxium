package main

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the runs that take one definition set, on PostgreSQL through the commands (ADR-0156). The folders, rows and names are made up,
// and every helper starts with rhs; none declares a method.

// rhsDB is a migrated database of the test: its connection string, the file that holds it and a connection of the test.
func rhsDB(t *testing.T) (string, string, *sql.DB) {
	t.Helper()
	pgconn.TestInParallel(t)
	dsn := pgconn.NewMigratedTestDatabase(t)
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return dsn, dsnFile(t, dsn), db
}

// rhsEvents is the record of the definitions of the KG main: its rows, by set number and effective hash.
func rhsEvents(t *testing.T, dsn string) []graph.DefinitionEvent {
	t.Helper()
	events, _ := rhsMain(t, dsn)
	return events
}

// rhsMain is the record of the definitions of the KG main and the sets its versions carry, in order.
func rhsMain(t *testing.T, dsn string) ([]graph.DefinitionEvent, []kernel.Hash) {
	t.Helper()
	models, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	if err != nil {
		t.Fatal(err)
	}
	st, err := pgstore.Open(context.Background(), pgstore.Config{DSN: dsn, Models: models})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	kg, err := st.GetKG(context.Background(), graph.MainAlias)
	if err != nil {
		t.Fatal(err)
	}
	events, err := st.DefinitionEvents(context.Background(), kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	versions, err := st.Versions(context.Background(), kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	sets := make([]kernel.Hash, 0, len(versions))
	for _, v := range versions {
		sets = append(sets, v.DefinitionSetHash)
	}
	return events, sets
}

// rhsText is the one text a query of the test gives.
func rhsText(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	var out string
	if err := db.QueryRow(query, args...).Scan(&out); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return out
}

// [REQ-795] [REQ-794]
// The KG main that a run makes with a set of a number writes with that set from its first change and says so in its record (ADR-0156): a
// server that starts later with an older set of the same model (a copy of the folder from before the import) judges itself behind, leaves
// the KG as it is and says why, instead of taking it back to its set as it would a KG without a row.
func TestRhsAKGARunMadeTellsAServerOfAnOlderSetThatItIsBehind(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	older := copyDataFolder(t, dir)
	dsn, file, _ := rhsDB(t)
	if code, out, errOut := ingestLedgerInto(t, d, file, dir, writeLedger(t, "org.management_department")); code != exitOK || !strings.Contains(out, "stored D-2") {
		t.Fatalf("the run that makes main: %d %s%s", code, out, errOut)
	}
	made := rhsEvents(t, dsn)
	if len(made) != 1 || made[0].SetNo != 2 || made[0].FromSeq != 1 || made[0].Generation != 1 {
		t.Fatalf("the KG main says the set it was made with: %+v", made)
	}
	_, stop, logged, _ := hldServe(t, dsn, "-store-data-dir", older)
	stop()
	if text := logged(); !strings.Contains(text, "left the definitions a KG writes with") || !strings.Contains(text, pgstore.ReasonServerBehind) ||
		strings.Contains(text, "moved a KG") {
		t.Fatalf("the server of D-1 does not say it is behind: %s", text)
	}
	if after := rhsEvents(t, dsn); len(after) != 1 || after[0] != made[0] {
		t.Fatalf("the server of D-1 took the KG back: %+v", after)
	}
}

// [REQ-795]
// A set whose mapping alone changed is followed with no physical work (the record of the shape stays as it was) and one row of the record
// of the definitions; the version of the run after it carries the new effective hash, so its id is not the one the old set would give. A
// run of the command without the folder, whose set is the standard model alone (D-0), is refused before a run is opened when the KG writes
// with a set ahead of it, with what to do next.
func TestRhsAMappingAloneMovesTheKGWithoutPhysicalWorkAndARunBehindIsRefused(t *testing.T) {
	r := irpNew(t)
	folder := t.TempDir()
	files := t.TempDir()
	src := putFile(t, files, "source.json", []byte(irpOtherSource))
	racks := sampleDir + "sample/racks.csv"
	run := func(mapping string, withFolder bool) (int, string, string) {
		args := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", src, "-mapping", putFile(t, files, "mapping.json", []byte(mapping)),
			"-input", "ds_racks=" + racks}
		if withFolder {
			args = append(args, "-data-dir", folder)
		}
		return r.irpExec(args...)
	}
	if code, out, errOut := run(irpOtherMapping, true); code != exitOK || !strings.Contains(out, "stored D-1") {
		t.Fatalf("the first run: %d %s%s", code, out, errOut)
	}
	db, err := sql.Open("postgres", rhsRaw(t, r.dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	shape := rhsText(t, db, `SELECT applied_at::text || registry_hash FROM kg_schema_state`)
	_, before := rhsMain(t, rhsRaw(t, r.dsn))
	r.irpAdvance(time.Hour)
	changed := strings.Replace(irpOtherMapping, `"attributes":[{"attribute":"name","column":"rack_name"}]`,
		`"attributes":[{"attribute":"name","column":"rack_name"},{"attribute":"total_u","column":"total_u"}]`, 1)
	if changed == irpOtherMapping {
		t.Fatal("the mapping was not changed")
	}
	if code, out, errOut := run(changed, true); code != exitOK || !strings.Contains(out, "stored D-2") || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("the run of the changed mapping: %d %s%s", code, out, errOut)
	}
	if got := rhsText(t, db, `SELECT applied_at::text || registry_hash FROM kg_schema_state`); got != shape {
		t.Errorf("a mapping alone changed the record of the shape: %s, was %s", got, shape)
	}
	events, after := rhsMain(t, rhsRaw(t, r.dsn))
	if len(events) != 2 || events[0].SetNo != 1 || events[1].SetNo != 2 || events[1].ModelHash != events[0].ModelHash {
		t.Fatalf("the record of the definitions: %+v", events)
	}
	if len(before) == 0 || len(after) <= len(before) || before[len(before)-1] != events[0].SetHash || after[len(after)-1] != events[1].SetHash {
		t.Errorf("the versions carry %v then %v; the sets are %s and %s", before, after, events[0].SetHash, events[1].SetHash)
	}
	code, out, errOut := run(changed, false)
	if code != exitFailure || !strings.Contains(errOut, "ingest_kg_definitions_ahead") && !strings.Contains(errOut, "writes with definitions ahead") ||
		!strings.Contains(errOut, "-data-dir") || strings.Contains(out, "ingest run=") {
		t.Fatalf("a run of the standard model alone on a KG of D-2: %d %s%s", code, out, errOut)
	}
}

// rhsRaw is the connection string of a file of one.
func rhsRaw(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

// [REQ-795]
// In a KG of two sources, a run of one source keeps the marks of the sources (ADR-0130) as they were: the other source keeps the definitions
// it applied last, and the next run of the first source sees that its own changed (the computation of a source reads the others). The
// definitions the KG writes with follow the folder, one row a set.
func TestRhsARunOfOneSourceOfTwoKeepsTheMarksOfTheOther(t *testing.T) {
	r := irpNew(t)
	folder := t.TempDir()
	if code, out, errOut := r.irpExec(r.irpArgs("-data-dir", folder)...); code != exitOK || !strings.Contains(out, "stored D-1") {
		t.Fatalf("the first source: %d %s%s", code, out, errOut)
	}
	db, err := sql.Open("postgres", rhsRaw(t, r.dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	applied := func(source string) string {
		return rhsText(t, db, `SELECT encode(applied_definition_set, 'hex') FROM source_state WHERE source_id = $1`, source)
	}
	example := applied("src_example_files")
	dir := t.TempDir()
	src, mp := putFile(t, dir, "source.json", []byte(irpOtherSource)), putFile(t, dir, "mapping.json", []byte(irpOtherMapping))
	r.irpAdvance(time.Hour)
	if code, out, errOut := r.irpExec("ingest", "run", "-store-dsn-file", r.dsn, "-source", src, "-mapping", mp, "-input", "ds_racks="+sampleDir+"sample/racks.csv",
		"-data-dir", folder); code != exitOK || !strings.Contains(out, "stored D-2") {
		t.Fatalf("the second source: %d %s%s", code, out, errOut)
	}
	other := applied("src_irp_other")
	if applied("src_example_files") != example || other == example {
		t.Fatalf("the run of the second source changed the mark of the first: %s, %s (was %s)", applied("src_example_files"), other, example)
	}
	r.irpAdvance(time.Hour)
	if code, out, errOut := r.irpExec(r.irpArgs("-data-dir", folder)...); code != exitOK || !strings.Contains(out, "nothing changed") {
		t.Fatalf("the first source again: %d %s%s", code, out, errOut)
	}
	if got := rhsText(t, db, `SELECT (counts->'marks'->>'set_changed') FROM sync_run r JOIN source_state s USING (src_no) WHERE s.source_id = 'src_example_files'
		ORDER BY run_no DESC LIMIT 1`); got != "true" {
		t.Errorf("the run of the first source after the second was put does not see that its set changed: %s", got)
	}
	if applied("src_example_files") != other || applied("src_irp_other") != other {
		t.Errorf("the marks after the run: %s %s, want %s", applied("src_example_files"), applied("src_irp_other"), other)
	}
	if events := rhsEvents(t, rhsRaw(t, r.dsn)); len(events) != 2 || events[0].SetNo != 1 || events[1].SetNo != 2 {
		t.Errorf("the record of the definitions: %+v", events)
	}
	var hash kernel.Hash
	if events := rhsEvents(t, rhsRaw(t, r.dsn)); len(events) == 2 {
		hash = events[1].SetHash
	}
	if got := rhsText(t, db, `SELECT encode(definition_set_hash, 'hex') FROM sync_run_definitions ORDER BY run_no DESC LIMIT 1`); got != hash.String() {
		t.Errorf("the record of the last run keeps the set %s, the KG writes with %s", got, hash)
	}
}
