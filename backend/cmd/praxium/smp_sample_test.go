package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The tests of `praxium sample-source` (REQ-419, ADR-0200). The data is invented; the hosts are example.test and the loopback of the test server.
// Every helper starts with smp.

const smpSecret = "smp-client-secret-1b7d"

func smpWorld(t *testing.T) sampleWorld {
	t.Helper()
	w, err := sampleWorldOf(3, sampleMinScale)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Racks) == 0 || len(w.Servers) < 4 {
		t.Fatalf("the world has %d racks and %d servers", len(w.Racks), len(w.Servers))
	}
	return w
}

func smpServer(t *testing.T) *httptest.Server {
	t.Helper()
	n := 0
	api := newSampleAPI(smpWorld(t), smpSecret, func() time.Time { return time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC) }, func() string { n++; return "smp-token-" + string(rune('a'+n)) })
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	return srv
}

func smpCall(t *testing.T, method, target, token string, form url.Values) (int, map[string]any) {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, unwrapErrorBody(out)
}

func smpToken(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	code, out := smpCall(t, http.MethodPost, srv.URL+"/v1/oauth2/token", "", url.Values{"grant_type": {"client_credentials"}, "client_id": {sampleClientID}, "client_secret": {smpSecret}})
	tok, _ := out["access_token"].(string)
	if code != http.StatusOK || tok == "" || out["expires_in"] == nil {
		t.Fatalf("token: %d %v", code, out)
	}
	return tok
}

// [REQ-419] The API asks for a token (a wrong secret and a call with none are refused), pages the racks by a page number with the total, gives the
// address of the next page in the body of the servers, and refuses everything but reading.
func TestSmpTheAPIGivesATokenPagesAndOnlyReads(t *testing.T) {
	srv := smpServer(t)
	world := smpWorld(t)
	if code, _ := smpCall(t, http.MethodGet, srv.URL+"/v1/racks", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := smpCall(t, http.MethodPost, srv.URL+"/v1/oauth2/token", "", url.Values{"grant_type": {"client_credentials"}, "client_id": {sampleClientID}, "client_secret": {"wrong"}}); code != http.StatusUnauthorized {
		t.Fatalf("wrong secret: %d", code)
	}
	tok := smpToken(t, srv)
	code, out := smpCall(t, http.MethodGet, srv.URL+"/v1/racks?page=1&page_size=1", tok, nil)
	if code != http.StatusOK || int(out["total"].(float64)) != len(world.Racks) || len(out["items"].([]any)) != 1 {
		t.Fatalf("racks: %d %v", code, out)
	}
	seen, next := 0, srv.URL+"/v1/servers?page_size=3"
	for pages := 0; next != "" && pages < 100; pages++ {
		code, out = smpCall(t, http.MethodGet, next, tok, nil)
		if code != http.StatusOK {
			t.Fatalf("servers: %d %v", code, out)
		}
		seen += len(out["items"].([]any))
		next, _ = out["next"].(string)
		if next != "" && !strings.HasPrefix(next, srv.URL+"/v1/servers?") {
			t.Fatalf("next is not an address of this API: %s", next)
		}
	}
	if seen != len(world.Servers) || next != "" {
		t.Fatalf("the pages gave %d of %d servers", seen, len(world.Servers))
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		if code, _ := smpCall(t, m, srv.URL+"/v1/racks", tok, nil); code != http.StatusMethodNotAllowed {
			t.Errorf("%s was not refused: %d", m, code)
		}
	}
	if code, _ := smpCall(t, http.MethodGet, srv.URL+"/v1/racks?page=0", tok, nil); code != http.StatusBadRequest {
		t.Errorf("page 0: %d", code)
	}
}

// [REQ-419] The secret file is made with a value nobody printed, is kept (the same on the next start), and the commands never print it.
func TestSmpTheSecretIsKeptInAFileAndNeverPrinted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.secret")
	rnd := func(int) string { return "smp-random-value-55aa" }
	first, err := sampleSecret(path, rnd)
	if err != nil || first != "smp-random-value-55aa" {
		t.Fatalf("%q %v", first, err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", st, err)
	}
	again, err := sampleSecret(path, func(int) string { return "another" })
	if err != nil || again != first {
		t.Fatalf("the secret changed: %q %v", again, err)
	}
	d, _, stop := apiDeps(nil, nil)
	defer stop()
	for _, args := range [][]string{{"sample-source", "sql"}, {"sample-source", "definitions", "http-source"}, {"sample-source", "definitions", "mapping"}} {
		var out, errOut bytes.Buffer
		if code := execute(args, &out, &errOut, d); code != exitOK || strings.Contains(out.String()+errOut.String(), first) {
			t.Fatalf("%v: %d %s", args, code, errOut.String())
		}
	}
}

// [REQ-419] The definitions it gives are definitions this build accepts (the source of the API, the source of the database, the mapping),
// their addresses are the ones the flags gave, and a command line that is not one is refused.
func TestSmpTheDefinitionsAreAcceptedAndTakeTheirAddressesFromTheFlags(t *testing.T) {
	d, _, stop := apiDeps(nil, nil)
	defer stop()
	run := func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := execute(append([]string{"sample-source"}, args...), &out, &errOut, d)
		return code, out.String(), errOut.String()
	}
	code, api, errOut := run("definitions", "http-source", "-base-url", "https://sample.example.test/v1", "-secret", "sec_demo")
	if code != exitOK {
		t.Fatalf("%d %s", code, errOut)
	}
	src, err := ingest.ParseAdapterSource(strings.NewReader(api))
	if err != nil || src.Connection.BaseURL != "https://sample.example.test/v1" || len(src.Datasets) != 2 {
		t.Fatalf("http source: %v %+v", err, src.Connection)
	}
	code, db, errOut := run("definitions", "postgres-source", "-host", "db.example.test", "-schema", "demo")
	if code != exitOK {
		t.Fatalf("%d %s", code, errOut)
	}
	pg, err := ingest.ParseAdapterSource(strings.NewReader(db))
	if err != nil || pg.Connection.Host != "db.example.test" || pg.Connection.SSLMode != ingest.SSLVerifyFull || pg.Datasets[0].Table != "demo.racks" {
		t.Fatalf("postgres source: %v %+v", err, pg.Connection)
	}
	code, mp, errOut := run("definitions", "mapping")
	if code != exitOK {
		t.Fatalf("%d %s", code, errOut)
	}
	if _, err := ingest.ParseMapping(strings.NewReader(mp)); err != nil {
		t.Fatalf("mapping: %v", err)
	}
	for _, args := range [][]string{{}, {"nothing"}, {"definitions"}, {"definitions", "other"}, {"sql", "-schema", "Bad;Name"}, {"sql", "-scale", "10"}, {"serve"},
		{"serve", "-secret-file", "x", "-addr", "192.0.2.1:8099"}} {
		if code, _, _ := run(args...); code != exitUsage {
			t.Errorf("%v was not refused as a usage error: %d", args, code)
		}
	}
}

// [REQ-419] The SQL makes the tables of the world and a role that can read them and cannot write, and has no password in it.
func TestSmpTheSQLMakesTheTablesAndARoleThatOnlyReads(t *testing.T) {
	world := smpWorld(t)
	script := sampleSQL(world, "smp_demo", "smp_reader_role")
	if strings.Contains(strings.ToLower(script), "password '") && !strings.Contains(script, "<a password from your own secret>") {
		t.Fatal("the script has a password")
	}
	db, err := sql.Open("postgres", pgconn.NewTestDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DROP OWNED BY smp_reader_role")
		_, _ = db.ExecContext(ctx, "DROP ROLE IF EXISTS smp_reader_role")
	})
	// The setting of the role is kept for the whole server, where a test of another package counts the settings it finds; the grants alone are what this test
	// runs, and the statement of the setting is only looked for in the script.
	const setting = "ALTER ROLE smp_reader_role SET default_transaction_read_only = on;\n"
	if !strings.Contains(script, setting) {
		t.Fatal("the role is not made read only by default")
	}
	if _, err := db.ExecContext(ctx, strings.Replace(script, setting, "", 1)); err != nil {
		t.Fatalf("the script: %v", err)
	}
	var racks, servers int
	if err := db.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM smp_demo.racks), (SELECT count(*) FROM smp_demo.servers)").Scan(&racks, &servers); err != nil || racks != len(world.Racks) || servers != len(world.Servers) {
		t.Fatalf("rows %d/%d: %v", racks, servers, err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "SET ROLE smp_reader_role"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM smp_demo.servers").Scan(&n); err != nil || n != servers {
		t.Fatalf("the role cannot read: %v", err)
	}
	for _, stmt := range []string{"DELETE FROM smp_demo.servers", "UPDATE smp_demo.racks SET name = 'x'", "INSERT INTO smp_demo.racks (rack_id, name) VALUES ('r', 'n')", "DROP TABLE smp_demo.racks", "CREATE TABLE smp_demo.t (a int)"} {
		if _, err := conn.ExecContext(ctx, stmt); err == nil {
			t.Errorf("the role could run %q", stmt)
		}
	}
}

// [REQ-419] The definitions it gives read the API it serves: a run of the source with the secret in files reads every rack and server, makes
// the objects and the links, and no output holds the secret.
func TestSmpTheDefinitionsReadTheAPIToTheEnd(t *testing.T) {
	r := irpNew(t)
	srv := smpServer(t)
	world := smpWorld(t)
	dir := t.TempDir()
	var src, mp, errOut bytes.Buffer
	for _, c := range []struct {
		out  *bytes.Buffer
		args []string
	}{{&src, []string{"sample-source", "definitions", "http-source", "-base-url", srv.URL + "/v1"}}, {&mp, []string{"sample-source", "definitions", "mapping"}}} {
		if code := execute(c.args, c.out, &errOut, r.d); code != exitOK {
			t.Fatalf("%v: %s", c.args, errOut.String())
		}
	}
	srcFile := putFile(t, dir, "source.json", src.Bytes())
	mapFile := putFile(t, dir, "mapping.json", mp.Bytes())
	user := putFile(t, dir, "user", []byte(sampleClientID))
	pass := putFile(t, dir, "pass", []byte(smpSecret+"\n"))
	code, out, errText := r.irpExec("ingest", "run", "-store-dsn-file", r.dsn, "-source", srcFile, "-mapping", mapFile,
		"-credential", "sec_sample.username="+user, "-credential", "sec_sample.password="+pass)
	if code != exitOK || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("code %d: %s\n%s", code, errText, out)
	}
	for _, want := range []string{"dataset ds_racks coverage=complete", "dataset ds_servers coverage=complete"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "records="+itoaTest(len(world.Servers))+" ") {
		t.Errorf("the servers were not all read (%d):\n%s", len(world.Servers), out)
	}
	if strings.Contains(out+errText, smpSecret) {
		t.Fatalf("the secret is in the output")
	}
}

func itoaTest(n int) string { b, _ := json.Marshal(n); return string(b) }
