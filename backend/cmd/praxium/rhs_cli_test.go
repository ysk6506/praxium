package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/memstore"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the runs that take one definition set, on PostgreSQL through the commands, and the parts of the command line and the server
// that need no database (ADR-0156). The folders, rows and names are made up, and every helper starts with rhs; none declares a method.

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

// [REQ-795]
// Bringing a KG to the set of a run on the PostgreSQL store (ADR-0156): a KG of the standard model is first given the place of the
// organization properties of the set (the physical addition of that one KG) and then moved; a KG whose lease another holds, or that a run
// of another set reads and is not over, cannot move yet (graph_lease_held, the run waits); a KG whose shape conflicts with the model cannot be brought; a KG that is not there is its own
// error. The sources of a kit say the set of a run they began and nothing for another setup.
func TestRhsBringingAKGToTheSetOfARunOnThePostgreSQLStore(t *testing.T) {
	ctx := context.Background()
	dsn, kg := hldMainKG(t, "rhs-bring")
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	st, next := hldHeldStore(t, d, dsn, dir)
	runs := &atomic.Pointer[runGuard]{}
	p := pgFollow{st: st, log: slog.New(slog.DiscardHandler), clock: kernel.NewManualClock(time.Unix(4000, 0)), owner: "follow-rhs", runs: runs}

	lease, err := st.AcquireLease(ctx, graph.LeaseRequest{KG: kg.ID, Owner: "run-elsewhere", Semantic: 1, TTL: time.Hour, Now: time.Unix(4000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.bringKG(ctx, next, kg.ID); kernel.CodeOf(err) != graph.CodeLeaseHeld {
		t.Fatalf("a KG whose lease another holds: %v", err)
	}
	if err := st.ReleaseLease(ctx, lease); err != nil {
		t.Fatal(err)
	}
	guard := runGuard(func(context.Context, graph.KGID, kernel.Hash, int64) (int64, error) {
		return 0, errors.New("the record of runs cannot be read")
	})
	runs.Store(&guard)
	if err := p.bringKG(ctx, next, kg.ID); kernel.CodeOf(err) != ingest.CodeKGDefinitionsNotMoved || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("a KG whose runs cannot be read: %v", err)
	}
	busy := runGuard(func(context.Context, graph.KGID, kernel.Hash, int64) (int64, error) { return 7, nil })
	runs.Store(&busy)
	if err := p.bringKG(ctx, next, kg.ID); kernel.CodeOf(err) != graph.CodeLeaseHeld || !strings.Contains(err.Error(), "the run 7 of the KG") {
		t.Fatalf("a KG that a run of another set reads and is not over: %v", err)
	}
	free := pgFollow{st: st, log: p.log, clock: p.clock, owner: "follow-rhs"}
	if err := free.bringKG(ctx, next, kg.ID); err != nil {
		t.Fatalf("a KG of the standard model brought to D-%d: %v", next.setNo, err)
	}
	events, err := st.DefinitionEvents(ctx, kg.ID)
	if err != nil || len(events) != 1 || events[0].SetNo != next.setNo || events[0].ModelHash != next.reg.Hash() {
		t.Fatalf("the record after the bringing: %+v %v", events, err)
	}
	if err := p.bringKG(ctx, next, kg.ID); err != nil {
		t.Fatalf("a KG that writes with the set: %v", err)
	}
	if err := p.bringKG(ctx, next, hldKG(t, "kg-0000000000000eee")); kernel.CodeOf(err) != graph.CodeKGNotFound {
		t.Fatalf("a KG that is not there: %v", err)
	}

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`UPDATE kg_schema_state SET manifest = jsonb_set(manifest, '{types,0,docs,0,kind}',
		CASE WHEN manifest#>>'{types,0,docs,0,kind}' = 'string' THEN '"integer"'::jsonb ELSE '"string"'::jsonb END)`); err != nil {
		t.Fatal(err)
	}
	other, again := hldHeldStore(t, d, dsn, dir)
	q := pgFollow{st: other, log: p.log, clock: p.clock, owner: "follow-rhs"}
	if err := q.bringKG(ctx, again, kg.ID); kernel.CodeOf(err) != ingest.CodeKGDefinitionsNotMoved || !strings.Contains(err.Error(), pgstore.ReasonNotAdditive) {
		t.Fatalf("a KG whose shape conflicts with the model: %v", err)
	}

	kit := &sourceKit{}
	run := &sourceRun{setNo: 4, setHash: next.setHash}
	if got := kit.DefinitionsOf(run); got.No != 4 || got.Hash != next.setHash {
		t.Errorf("the set of a run of the kit: %+v", got)
	}
	if got := kit.DefinitionsOf(nil); got.No != 0 || got.Hash != (kernel.Hash{}) {
		t.Errorf("the set of a setup the kit did not begin: %+v", got)
	}
	if err := kit.Bring(ctx, run, kg.ID); err != nil {
		t.Errorf("a run of a kit without a store brings nothing: %v", err)
	}
	if err := kit.Bring(ctx, nil, kg.ID); err != nil {
		t.Errorf("a setup the kit did not begin brings nothing: %v", err)
	}
}

// [REQ-795]
// What the command line holds once it followed the definitions, here over a store without a physical shape (ADR-0156): a folder whose
// definitions cannot be read refuses the run before anything is held; a folder whose head no longer holds the source of the run (another
// writer changed it) refuses it with what to do. The command holds the set of the head, brings no KG without a PostgreSQL store, and
// reads the files of its own source alone.
func TestRhsTheCommandLineHoldsTheSetItFollowedOrRefusesTheRun(t *testing.T) {
	ctx := context.Background()
	d := modelWiring(t)
	log := slog.New(slog.DiscardHandler)
	broken := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(broken, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, definitionsfile.FileName), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &cliRun{w: d, f: ingestFlags{dataDir: broken}, srcs: &cliSources{source: "src_rhs_files"}}
	err := r.follow(ctx, serveOptions{store: storePostgres, storeDataDir: broken}, &holder{}, memstore.New(), log)
	if kernel.CodeOf(err) != kernel.CodeInvalidValue || !strings.Contains(err.Error(), "cannot start") || !strings.Contains(err.Error(), definitionsfile.FileName) {
		t.Fatalf("a folder whose definitions cannot be read: %v", err)
	}
	if r.srcs.bundle != nil {
		t.Errorf("the command holds a set it could not read: %+v", r.srcs.bundle)
	}

	dir, _ := appliedFolder(t, d)
	h := &holder{}
	r = &cliRun{w: d, f: ingestFlags{dataDir: dir}, srcs: &cliSources{source: "src_rhs_files"}}
	err = r.follow(ctx, serveOptions{store: storePostgres, storeDataDir: dir}, h, memstore.New(), log)
	if kernel.CodeOf(err) != kernel.CodeConflict || !strings.Contains(err.Error(), "no longer holds source src_rhs_files") || !strings.Contains(err.Error(), "run this again") {
		t.Fatalf("a head without the source of the run: %v", err)
	}
	if b := h.now(); b == nil || b.setNo != 1 {
		t.Fatalf("the set the command followed: %+v", b)
	}
	if got := r.srcs.DefinitionsOf(nil); got.No != 1 || got.Hash != h.now().setHash {
		t.Errorf("the set the runs of the command read by: %+v, want D-1 %s", got, h.now().setHash)
	}
	if err := r.srcs.Bring(ctx, nil, hldKG(t, "kg-0000000000000d52")); err != nil {
		t.Errorf("the command brings a KG without a PostgreSQL store: %v", err)
	}
	if _, err := r.srcs.Reader("src_rhs_other"); kernel.CodeOf(err) != kernel.CodeNotFound || !strings.Contains(err.Error(), "src_rhs_files only") {
		t.Errorf("the reader of another source: %v", err)
	}
}

// [REQ-795]
// The runs of a server take the bundle it holds once it followed the head (ADR-0156): a following that fails fails the run as a setting
// before anything is read, and a head that holds no source has none to run, in the words that say how to import one. What the command
// line says of a run that did not succeed: a run that waits for the gate of its KG (a run of an older set works on it first) is left to
// go on with later; one that could not go on says why; one that failed says its code and reason, or that none was given.
func TestRhsARunTakesTheBundleOfItsFollowingAndTheCommandSaysWhyItDidNotSucceed(t *testing.T) {
	ctx := context.Background()
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	h := &holder{}
	failing := &following{h: h, read: func(context.Context) (*held, error) { return nil, errors.New("the head cannot be put together") }}
	kit := &sourceKit{w: d, loc: secretLocation{dataDir: dir}}
	takeHeld(kit, servedStore{held: h, follow: failing})
	if _, err := kit.Begin(ctx); setupClass(err) != ingest.EndConfig || !strings.Contains(err.Error(), "the head cannot be put together") {
		t.Errorf("a run whose following fails: %v (%s)", err, setupClass(err))
	}
	f, err := newFollowing(serverPlan{opts: serveOptions{store: storePostgres, storeDataDir: dir}}, d, h, memstore.New(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	kit = &sourceKit{w: d, loc: secretLocation{dataDir: dir}}
	takeHeld(kit, servedStore{held: h, follow: f})
	if _, err := kit.Begin(ctx); setupClass(err) != ingest.EndConfig || !strings.Contains(err.Error(), "holds no source") || !strings.Contains(err.Error(), "praxium ingest import") {
		t.Errorf("a run of a head without a source: %v (%s)", err, setupClass(err))
	}
	if b := h.now(); b == nil || b.setNo != 1 {
		t.Errorf("the set the server holds after the run followed the head: %+v", b)
	}

	for _, c := range []struct {
		name  string
		done  cliDone
		code  kernel.Code
		words []string
	}{
		{"a run that waits for the gate of its KG", cliDone{no: 7, res: ingest.FlowResult{Left: ingest.LeftGate}}, codeRunLeft,
			[]string{"the run R-000007 is left where it is", "it waits (kg_gate_taken)", "run the same command again later"}},
		{"a run that could not go on", cliDone{no: 8, res: ingest.FlowResult{Left: ingest.LeftStuck}, err: errors.New("the record of runs cannot be written")}, codeRunLeft,
			[]string{"could not go on", "cannot be written"}},
		{"a run that failed with its code", cliDone{no: 9, res: ingest.FlowResult{End: ingest.RunEnd{Stage: ingest.RunFailed, Code: string(ingest.CodeKGDefinitionsAhead),
			Reason: "KG main writes with D-3"}}}, ingest.CodeKGDefinitionsAhead, []string{"the run R-000009 ended as failed", "KG main writes with D-3"}},
		{"a run that failed without a code", cliDone{no: 10, res: ingest.FlowResult{End: ingest.RunEnd{Stage: ingest.RunFailed}}}, "ingest_run_failed",
			[]string{"the run R-000010 ended as failed", "no reason given"}},
	} {
		problems, err := runOutcome(c.done)
		if problems != 0 || kernel.CodeOf(err) != c.code {
			t.Errorf("%s: %d %v, want %s", c.name, problems, err, c.code)
			continue
		}
		for _, w := range c.words {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q does not say %q", c.name, err, w)
			}
		}
	}
}
