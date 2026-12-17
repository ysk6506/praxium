package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The values of the secrets of PostgreSQL sources (ADR-0157): the rows, the names and the hosts are made up, the account is the one
// scripts/with-postgres.sh makes for the tests over TCP, and nothing here reaches past the loopback. Every helper here starts with psm;
// they declare no method.

// psmAccount is the server of the tests over TCP: its port, its role and the password of the role.
type psmAccount struct {
	port       int
	user, pass string
}

func psmTCP(t *testing.T) psmAccount {
	t.Helper()
	pgconn.TestInParallel(t)
	get := func(name string) string {
		v, ok := kernel.LookupEnv("PRAXIUM_TEST_PG_TCP_" + name)
		if !ok || v == "" {
			t.Fatalf("PRAXIUM_TEST_PG_TCP_%s is not set: run the tests through scripts/with-postgres.sh", name)
		}
		return v
	}
	port, err := strconv.Atoi(get("PORT"))
	if err != nil {
		t.Fatal("PRAXIUM_TEST_PG_TCP_PORT is not a number")
	}
	return psmAccount{port: port, user: get("USER"), pass: get("PASSWORD")}
}

// psmSourceDB makes a database of the sources on the server of the tests, with the table servers_a (a key that holds the password, a key
// that holds it in base64, which become one key, and a plain key) and servers_b (a key that holds the password), and lets the role of the
// account read them. It gives the name of the database.
func psmSourceDB(t *testing.T, a psmAccount) string {
	t.Helper()
	db, err := sql.Open("postgres", pgconn.NewTestDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	b64 := base64.StdEncoding.EncodeToString([]byte(a.pass))
	for _, c := range []struct {
		stmt string
		args []any
	}{
		{`CREATE TABLE servers_a (asset_id text primary key, serial_number text, manufacturer text, owner text, note text)`, nil},
		{`CREATE TABLE servers_b (asset_id text primary key, serial_number text, manufacturer text, owner text, note text)`, nil},
		{`INSERT INTO servers_a VALUES ('web-' || $2, 'SN-1', 'Acme', $1, 'dsn postgresql://' || $1 || ':' || $2 || '@db.example.test/inv'),
		  ('web-' || $3, 'SN-1', 'Acme', 'other', 'b64 ' || $3), ('a-plain', 'SN-2', 'Acme', $1, 'nothing')`, []any{a.user, a.pass, b64}},
		{`INSERT INTO servers_b VALUES ('node-' || $1 || '-x', 'SN-1', 'Acme', 'other', 'y')`, []any{a.pass}},
		{`GRANT SELECT ON servers_a, servers_b TO "` + a.user + `"`, nil},
	} {
		if _, err := db.ExecContext(context.Background(), c.stmt, c.args...); err != nil {
			t.Fatalf("the source database: %v", err)
		}
	}
	var name string
	if err := db.QueryRowContext(context.Background(), `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	return name
}

// psmPGSource is a postgres source of the table at the port of the loopback, signed in with the password of the secret.
func psmPGSource(id string, rank, port int, database, table, secret string) string {
	return fmt.Sprintf(`{"version":1,"id":%q,"rank":%d,"adapter":"postgres","connection":{"host":"127.0.0.1","port":%d,"database":%q,"credential":{"secret_id":%q},"sslmode":"disable"},
	  "datasets":[{"id":"ds_servers","table":%q,"natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"serial_number"},{"name":"manufacturer"},{"name":"owner"},{"name":"note"}]}]}`, id, rank, port, database, secret, table)
}

// psmPutPassword puts the account as the password secret of the source at the port of the loopback.
func psmPutPassword(r *srkRig, id, scope string, port int, a psmAccount) {
	r.t.Helper()
	r.e.secOk(a.user+"\n"+a.pass+"\n", "put", id, "-kind", "password", "-data-dir", r.e.dataDir, "-secrets-key-file", r.keyFile,
		"-scope", scope, "-host", "127.0.0.1:"+strconv.Itoa(port))
}

// psmHTTPSource is an http source of the same dataset at base, signed in with Basic by the password secret.
func psmHTTPSource(id, base, secret string) string {
	return fmt.Sprintf(`{"version":1,"id":%q,"adapter":"http","connection":{"base_url":%q,"auth":{"kind":"basic","credential":{"secret_id":%q}}},
	  "datasets":[{"id":"ds_servers","request":{"path":"/servers"},"response_format":"json_lines","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"serial_number"},{"name":"manufacturer"},{"name":"owner"},{"name":"note"}]}]}`, id, base, secret)
}

// psmRows reads the one dataset of the source with the run's reader and gives its rows as key and fields, in order.
func psmRows(t *testing.T, run *sourceRun, sourceID string) []string {
	t.Helper()
	rd, err := run.reader(sourceID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for p, err := range rd.ReadPages(context.Background(), sourceID, run.sources[sourceID].Datasets[0], ingest.PageOptions{}) {
		if err != nil {
			t.Fatalf("the read of %s: %v", sourceID, err)
		}
		for _, row := range p.Rows {
			out = append(out, fmt.Sprintf("%s %v", row.Key, row.Fields))
		}
	}
	sort.Strings(out)
	return out
}

// [REQ-746] [REQ-744]
// The same records that hold the password and the user name of a password secret give the same rows through the PostgreSQL adapter
// and through the HTTP adapter (signed in with Basic by the same secret): the password is taken out of the values and so of the keys,
// the two keys that held it in two shapes are one key of two rows in both, and the user name stays.
func TestPsmTheTwoAdaptersGiveTheSameRowsForTheSameRecordsThatHoldTheSecret(t *testing.T) {
	a := psmTCP(t)
	database := psmSourceDB(t, a)
	b64 := base64.StdEncoding.EncodeToString([]byte(a.pass))
	var body bytes.Buffer
	for _, rec := range []map[string]string{
		{"asset_id": "web-" + a.pass, "serial_number": "SN-1", "manufacturer": "Acme", "owner": a.user, "note": "dsn postgresql://" + a.user + ":" + a.pass + "@db.example.test/inv"},
		{"asset_id": "web-" + b64, "serial_number": "SN-1", "manufacturer": "Acme", "owner": "other", "note": "b64 " + b64},
		{"asset_id": "a-plain", "serial_number": "SN-2", "manufacturer": "Acme", "owner": a.user, "note": "nothing"},
	} {
		if err := json.NewEncoder(&body).Encode(rec); err != nil {
			t.Fatal(err)
		}
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if user, pass, ok := req.BasicAuth(); !ok || user != a.user || pass != a.pass || req.URL.Path != "/v1/servers" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(body.Bytes())
	}))
	t.Cleanup(api.Close)
	apiPort := api.Listener.Addr().(*net.TCPAddr).Port
	r := srkNewRig(t)
	r.srkDefine(psmPGSource("src_db", 0, a.port, database, "servers_a", "sec_db"), "src_db")
	r.srkDefine(psmHTTPSource("src_api", "http://127.0.0.1:"+strconv.Itoa(apiPort)+"/v1", "sec_api"), "src_api")
	psmPutPassword(r, "sec_db", "src_db", a.port, a)
	psmPutPassword(r, "sec_api", "src_api", apiPort, a)
	run := r.srkBegin()
	fromDB, fromAPI := psmRows(t, run, "src_db"), psmRows(t, run, "src_api")
	if strings.Join(fromDB, "\n") != strings.Join(fromAPI, "\n") || len(fromDB) != 3 {
		t.Errorf("the rows differ:\n%s\n--\n%s", strings.Join(fromDB, "\n"), strings.Join(fromAPI, "\n"))
	}
	joined := strings.Join(fromDB, "\n")
	if strings.Count(joined, "web-*** map[asset_id:web-***") != 2 || !strings.Contains(joined, ":***@db.example.test/inv owner:"+a.user) ||
		!strings.Contains(joined, "a-plain map[asset_id:a-plain") {
		t.Errorf("the rows:\n%s", joined)
	}
	srkNoValue(t, joined, a.pass, b64)
}

// psmProxy passes the connections of a port of the loopback to the address. A server keeps the port of its own database away from its
// sources (the server of the tests is that database too), so its sources reach the server of the tests at this port.
func psmProxy(t *testing.T, target string) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var open []net.Conn
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", target)
			if err != nil {
				_ = in.Close()
				continue
			}
			mu.Lock()
			open = append(open, in, out)
			mu.Unlock()
			go func() { _, _ = io.Copy(out, in); _ = out.Close() }()
			go func() { _, _ = io.Copy(in, out); _ = in.Close() }()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range open {
			_ = c.Close()
		}
	})
	return ln.Addr().(*net.TCPAddr).Port
}

// psmServed is a development server on the PostgreSQL store with the reading of sources on: its service of the runs, its address and
// what it logged.
type psmServed struct {
	svc  *ingestsvc.Service
	addr string
	errs func() string
}

// psmServe starts the server with the arguments given after the store's, and stops it when the test ends.
func psmServe(t *testing.T, dsn string, extra ...string) psmServed {
	t.Helper()
	d, listeners, cancel := apiDeps(map[string]string{"/dev-token": fakeToken}, nil)
	files := d.env.ReadFile
	d.env.ReadFile = func(path string) ([]byte, error) {
		if data, err := files(path); err == nil {
			return data, nil
		}
		return os.ReadFile(path)
	}
	d.open = systemOpen
	services := make(chan *ingestsvc.Service, 1)
	d.ingestReady = func(s *ingestsvc.Service) { services <- s }
	errFile, errText := logFile(t)
	done := make(chan int, 1)
	args := append([]string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token",
		"-store", "postgres", "-store-dsn-file", dsnFile(t, dsn)}, extra...)
	go func() { done <- execute(args, &bytes.Buffer{}, errFile, d) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-patience(t, 20*time.Second):
		}
	})
	out := psmServed{errs: errText}
	select {
	case ln := <-listeners:
		out.addr = ln.Addr().String()
	case code := <-done:
		t.Fatalf("the server exited with %d: %s", code, errText())
	case <-patience(t, 30*time.Second):
		t.Fatalf("the server did not listen: %s", errText())
	}
	select {
	case out.svc = <-services:
	case <-patience(t, 30*time.Second):
		t.Fatalf("the server gave no service of the runs: %s", errText())
	}
	return out
}

// psmGet is the body of a GET of the API of the server, with the development token.
func psmGet(t *testing.T, s psmServed, path string) string {
	t.Helper()
	return psmSend(t, s, http.MethodGet, path, "")
}

// psmSend is the body of a call of the API of the server, with the development token.
func psmSend(t *testing.T, s psmServed, method, path, sent string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, "http://"+s.addr+path, strings.NewReader(sent))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	if sent != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %s %v", path, res.StatusCode, body, err)
	}
	return string(body)
}

// [REQ-746] [REQ-744]
// Two PostgreSQL sources name one server with a value that holds the password of their account (rank 0 and rank 1), and the first has
// two keys that hold it in two shapes: each read takes the password out of its rows before they are rows, so the name that won, the
// name that lost, the keys of the records, the words of the source_conflict and of the duplicate_key the two keys became hold the mark,
// and the objects, the problems of the records (as the store keeps them for the command line, and as the REST route of the record problems
// gives them), the runs, the sources and the log hold no value of the password.
func TestPsmTheValuesOfTheSecretOfTwoPostgresSourcesWhoseValuesLoseAreInNoSentenceAndNoAnswer(t *testing.T) {
	a := psmTCP(t)
	database := psmSourceDB(t, a)
	b64 := base64.StdEncoding.EncodeToString([]byte(a.pass))
	port := psmProxy(t, "127.0.0.1:"+strconv.Itoa(a.port))
	r := srkNewRig(t)
	r.srkDefine(psmPGSource("src_a", 0, port, database, "servers_a", "sec_a"), "src_a")
	r.srkDefine(psmPGSource("src_b", 1, port, database, "servers_b", "sec_b"), "src_b")
	psmPutPassword(r, "sec_a", "src_a", port, a)
	psmPutPassword(r, "sec_b", "src_b", port, a)
	dsn := pgstore.NewTestDatabase(t)
	s := psmServe(t, dsn, "-store-data-dir", r.e.dataDir, "-source-ingestion", "-secrets-key-file", r.keyFile, "-instance-name", "praxium-0")
	var kg graph.KGID
	for _, src := range []string{"src_a", "src_b"} {
		no, err := s.svc.Start(context.Background(), graph.MainAlias, src, []string{ingest.GuardFirstApply})
		if err != nil {
			t.Fatal(err)
		}
		run := isvAwait(t, s.svc, no)
		if run.Stage != string(ingest.RunSucceeded) {
			t.Fatalf("the run of %s ended as %+v", src, run)
		}
		if kg, err = kernel.ParseID[graph.KGKind](run.KG); err != nil {
			t.Fatal(err)
		}
	}
	d := wiring{deps: fixedDeps()}
	d.env.ReadFile = os.ReadFile
	st, closeStore, err := openIngestStore(context.Background(), pgLink{dsnFile: dsnFile(t, dsn)}, d, partRuns)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeStore() }()
	var problems []string
	for _, src := range []string{"src_a", "src_b"} {
		list, _, err := st.SourceProblems(context.Background(), kg, src, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list {
			problems = append(problems, src+" "+p.Kind+" "+p.Key+" "+p.Reason)
		}
	}
	joined := strings.Join(problems, "\n")
	if !strings.Contains(joined, `src_b source_conflict node-***-x `) || !strings.Contains(joined, `"node-***-x" from f_src_b lost to "web-***" from f_src_a (dataset ds_servers, key web-***)`) ||
		!strings.Contains(joined, "src_a duplicate_key web-*** ") {
		t.Fatalf("the problems of the records:\n%s", joined)
	}
	objects := psmSend(t, s, http.MethodPost, "/v1/kgs/main/objects:search", `{"object_type":"PhysicalServer","shape":"items"}`)
	if !strings.Contains(objects, `"web-***"`) || strings.Contains(objects, "node-") {
		t.Errorf("the objects: %s", objects)
	}
	lost := psmGet(t, s, "/v1/kgs/main/sources/src_b/record-problems?filter[kind][equals]=source_conflict")
	if !strings.Contains(lost, `"key":"node-***-x"`) || !strings.Contains(lost, `\"node-***-x\" from f_src_b lost to \"web-***\" from f_src_a (dataset ds_servers, key web-***)`) {
		t.Errorf("the record problems of the source that lost: %s", lost)
	}
	dup := psmGet(t, s, "/v1/kgs/main/sources/src_a/record-problems?filter[kind][equals]=duplicate_key")
	if !strings.Contains(dup, `"key":"web-***"`) || !strings.Contains(dup, "duplicate_key") {
		t.Errorf("the record problems of the source whose two keys became one: %s", dup)
	}
	for _, text := range []string{joined, objects, lost, dup, psmGet(t, s, "/v1/kgs/main/sources/src_a/record-problems"), psmGet(t, s, "/v1/sync-runs"),
		psmGet(t, s, "/v1/sources"), psmGet(t, s, "/v1/sources/src_a"), s.errs()} {
		srkNoValue(t, text, a.pass, b64)
	}
}
