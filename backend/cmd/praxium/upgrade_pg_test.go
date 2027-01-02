package main

import (
	"context"
	"database/sql"
	"net"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The upgrade integration test (REQ-817, the guide definitions-and-upgrades.md 4): a database that the last release left is brought up by the server of this build,
// in the order the guide gives. The release is v0.1.0-beta.2: migrations to 0015, generator 15, computation rules 4, and no graph stores, saved queries, audit
// record or observability. What it makes is not built by that release but by this build and then taken back to what the release leaves, so that the test needs no
// old executable: the tables, the columns and the functions the later migrations made are dropped, the rows that say which migrations ran, which generator made
// the KG and which computation rules a source applied with are set back. The storage schema of the KG is the one of this build, which differs from generator 15's
// only in its query schemas (generator 16 adds no table); the start remakes those. Every helper it adds starts with upg.

const (
	upgReleaseMigration = 15 // the last migration of v0.1.0-beta.2
	upgReleaseGenerator = 15
	upgReleaseRules     = 4
)

// upgSet lists one column of a query as a set.
func upgSet(t *testing.T, db *sql.DB, q string) map[string]bool {
	t.Helper()
	rows, err := db.Query(q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out[s] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// upgAge takes the database back to what the release left: whatever the public schema has beyond a database migrated to the release is dropped (tables,
// then columns, then functions), the migrations after it are forgotten, and the numbers the release wrote are set back.
func upgAge(t *testing.T, dsn, release string) {
	t.Helper()
	upgAgeTo(t, dsn, release, upgNumbers{upgReleaseMigration, upgReleaseGenerator, upgReleaseRules})
}

// upgNumbers are the numbers a release wrote: its last migration, its generator and the rules of its computation.
type upgNumbers struct{ migration, generator, rules int }

// upgAgeTo is upgAge for the release of the numbers.
func upgAgeTo(t *testing.T, dsn, release string, to upgNumbers) {
	t.Helper()
	open := func(dsn string) *sql.DB {
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	db, ref := open(dsn), open(release)
	const tables = `SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`
	const columns = `SELECT table_name || '.' || column_name FROM information_schema.columns WHERE table_schema = 'public'`
	const funcs = `SELECT p.oid::regprocedure::text FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public' AND p.prokind = 'f'`
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	had := upgSet(t, ref, tables)
	for _, name := range sorted(upgSet(t, db, tables)) {
		if !had[name] {
			exec(`DROP TABLE public."` + name + `" CASCADE`)
		}
	}
	hadCols := upgSet(t, ref, columns)
	for _, c := range sorted(upgSet(t, db, columns)) {
		if table, col, _ := strings.Cut(c, "."); !hadCols[c] && had[table] {
			exec(`ALTER TABLE public."` + table + `" DROP COLUMN "` + col + `" CASCADE`)
		}
	}
	hadFuncs := upgSet(t, ref, funcs)
	for _, f := range sorted(upgSet(t, db, funcs)) {
		if !hadFuncs[f] {
			exec(`DROP FUNCTION ` + f + ` CASCADE`)
		}
	}
	exec(`DELETE FROM schema_migrations WHERE version > $1`, to.migration)
	exec(`UPDATE source_state SET applied_computation_rules = $1`, to.rules)
	exec(`UPDATE kg_schema_state SET generator_version = $1, manifest = jsonb_set(manifest, '{generator_version}', to_jsonb($1::int))`, to.generator)
}

func sorted(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// upgServers lists the ids of the physical servers of the KG main in the answer of the server (the first list in its data).
func upgServers(t *testing.T, s *gsdServer) []string {
	t.Helper()
	var seen []string
	code, out := s.gsdCall(t, &seen, http.MethodPost, "/v1/kgs/main/objects:search", `{"object_type":"PhysicalServer","shape":"items"}`, "")
	if code != http.StatusOK {
		t.Fatalf("the objects: %d %v", code, out)
	}
	// every object of the answer, wherever the answer keeps its list: a map with an object_id
	var ids []string
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			if id, ok := x["object_id"].(string); ok {
				ids = append(ids, id)
				return
			}
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(out["data"])
	sort.Strings(ids)
	if len(ids) == 0 {
		t.Logf("the answer has no list of objects: %s", seen[len(seen)-1])
	}
	return ids
}

// [REQ-817]
// The server of this build, started on the database that v0.1.0-beta.2 left (with a KG, its source applied, a data folder with definitions), runs the migrations
// the release did not have, raises the generator of the KG and says so in the log, reads what the release wrote, and stops the first run of the source at the
// computation rules (4 to this build's number) until the operator accepts that reason, as the guide says (4.1, 4.2); the data folder then takes an overlay
// with a scope key and the KG gets the schemas for callers cut by object conditions; and the run is copied into FalkorDB with a meta node of this build.
func TestUpgradeFromTheLastReleaseFollowsTheGuide(t *testing.T) {
	src := isvNewSource(t, srkTok1)
	close(src.release)
	r := srkNewRig(t)
	host := "127.0.0.1:" + strconv.Itoa(src.srv.Listener.Addr().(*net.TCPAddr).Port)
	r.srkDefine(srkHTTPSource("src_api", "http://"+host+"/v1", "sec_api"), "src_api")
	r.srkPutToken("sec_api", "src_api", host, srkTok1)
	dsn := pgstore.NewTestDatabase(t)
	serve := func(extra ...string) *gsdServer {
		return gsdServe(t, dsn, append([]string{"-store-data-dir", r.e.dataDir, "-source-ingestion", "-secrets-key-file", r.keyFile, "-instance-name", "praxium-0",
			"-definitions-poll", "0"}, extra...)...)
	}
	ctx := context.Background()

	// the release: a KG with a source applied once
	old := serve()
	no, err := old.svc.Start(ctx, graph.MainAlias, "src_api", []string{ingest.GuardFirstApply})
	if err != nil {
		t.Fatal(err)
	}
	if run := isvAwait(t, old.svc, no); run.Stage != string(ingest.RunSucceeded) {
		t.Fatalf("the run of the release ended as %+v: %s", run, old.errs())
	}
	servers := upgServers(t, old)
	if len(servers) != 2 {
		t.Fatalf("the release left %d servers", len(servers))
	}
	old.isvStop()
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var migrations int
	if err := db.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&migrations); err != nil || migrations <= upgReleaseMigration {
		t.Fatalf("the database of this build has %d migrations: %v", migrations, err)
	}
	upgAge(t, dsn, pgconn.NewTestDatabaseMigratedThrough(t, upgReleaseMigration))
	var left int
	if err := db.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&left); err != nil || left != upgReleaseMigration {
		t.Fatalf("the aged database has %d migrations: %v", left, err)
	}
	for _, table := range []string{"audit_record", "saved_query", "graph_store", "metric_point", "sync_run_input"} {
		var found sql.NullString
		if err := db.QueryRow(`SELECT to_regclass('public.` + table + `')::text`).Scan(&found); err != nil || found.Valid {
			t.Fatalf("the table %s is in the database of the release: %v %v", table, found, err)
		}
	}

	// this build: the server starts, in the order of the guide (4.2)
	fd := falkorsink.NewFake(t, "", fkoPassword)
	pw := putFile(t, t.TempDir(), "falkordb.pw", []byte(fkoPassword+"\n"))
	s := serve("-falkordb-addr", fd.Addr(), "-falkordb-password-file", pw)
	logs := s.errs()
	if !strings.Contains(logs, "bring the storage schema of a KG up to the generator of this build") || !strings.Contains(logs, `"from_generator":`+strconv.Itoa(upgReleaseGenerator)) ||
		!strings.Contains(logs, `"to_generator":`+strconv.Itoa(pgschema.GeneratorVersion)) {
		t.Errorf("the start does not say that the generator of the KG is raised:\n%s", logs)
	}
	var recorded int
	if err := db.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&recorded); err != nil || recorded != migrations {
		t.Errorf("the migrations after the release ran: %d of %d recorded: %v", recorded, migrations, err)
	}
	var generator int
	if err := db.QueryRow(`SELECT generator_version FROM kg_schema_state`).Scan(&generator); err != nil || generator != pgschema.GeneratorVersion {
		t.Errorf("the generator of the KG is %d, this build's is %d: %v", generator, pgschema.GeneratorVersion, err)
	}
	// what the release wrote is read, and the KG is followed
	if got := upgServers(t, s); !slices.Equal(got, servers) {
		t.Errorf("the servers of the release: %v, after the upgrade %v", servers, got)
	}
	var seen []string
	if code, out := s.gsdCall(t, &seen, http.MethodGet, "/v1/definitions-status", "", ""); code != http.StatusOK || !strings.Contains(seen[len(seen)-1], "followed") {
		t.Errorf("the definitions of the KG after the upgrade: %d %v", code, out)
	}

	// the first run of the source stops at the computation rules, and goes on when the operator accepts that reason
	no, err = s.svc.Start(ctx, graph.MainAlias, "src_api", nil)
	if err != nil {
		t.Fatal(err)
	}
	stopped := isvAwait(t, s.svc, no)
	if stopped.Stage != string(ingest.RunCanceled) || stopped.End.Code != string(ingest.CodeGuardStop) ||
		!slices.ContainsFunc(stopped.Guard, func(g ingest.GuardReason) bool { return g.Code == ingest.GuardRulesChanged && g.Stop }) {
		t.Fatalf("the first run after the upgrade: %+v %s", stopped, s.errs())
	}
	no, err = s.svc.Start(ctx, graph.MainAlias, "src_api", []string{ingest.GuardRulesChanged})
	if err != nil {
		t.Fatal(err)
	}
	if run := isvAwait(t, s.svc, no); run.Stage != string(ingest.RunSucceeded) {
		t.Fatalf("the run with the reason accepted ended as %+v: %s", run, s.errs())
	}
	var rules int
	if err := db.QueryRow(`SELECT applied_computation_rules FROM source_state WHERE source_id = 'src_api'`).Scan(&rules); err != nil || rules <= upgReleaseRules {
		t.Errorf("the source applied with rules %d, the release's were %d: %v", rules, upgReleaseRules, err)
	}
	if got := upgServers(t, s); !slices.Equal(got, servers) {
		t.Errorf("the servers after the run: %v, before %v", got, servers)
	}

	// the data folder takes an overlay with a scope key: the KG gets the schemas of the callers cut by object conditions (ADR-0204)
	d := modelWiring(t)
	overlay := writeModelFile(t, `{"format":"praxium-org-model","version":1,"overlays":[{"type":"PhysicalServer","properties":[{"name":"org.region","value_type":"string","scope_key":true}]}]}`)
	if code, out, errOut := modelCmd(t, d, "apply", "-file", overlay, "-data-dir", r.e.dataDir, "-endpoint", s.base, "-token", fakeToken); code != exitOK || !strings.Contains(out, "stored D-") {
		t.Fatalf("the overlay: %d %s%s", code, out, errOut)
	}
	var kgNo int64
	if err := db.QueryRow(`SELECT kg_no FROM kg_schema_state`).Scan(&kgNo); err != nil {
		t.Fatal(err)
	}
	for _, grade := range []model.Sensitivity{model.SensitivityOpen, model.SensitivityRestricted, model.SensitivityConfidential} {
		for _, watermark := range []bool{false, true} {
			name := pgschema.ScopedSchemaName(kgNo, grade, watermark)
			var have bool
			for i := 0; i < 250 && !have; i++ {
				if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, name).Scan(&have); err != nil {
					t.Fatal(err)
				}
				if !have {
					time.Sleep(20 * time.Millisecond)
				}
			}
			if !have {
				t.Errorf("the schema %s of the callers cut by object conditions is not made (%s, watermark %v): %s", name, grade, watermark, s.errs())
			}
		}
	}

	// the copy into FalkorDB writes the meta node of this build
	for i := 0; ; i++ {
		meta := fd.Meta("praxium_main")
		if hash, _ := meta["copied_hash"].(string); hash != "" {
			if meta["max_sensitivity"] == nil || meta["schema_version"] == nil || len(fd.Nodes("praxium_main")) != 2 {
				t.Errorf("the meta node of the copy: %v, nodes %d", meta, len(fd.Nodes("praxium_main")))
			}
			break
		}
		if i == 500 {
			t.Fatalf("the run was not copied into FalkorDB with a meta node: %v %s", meta, s.errs())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
