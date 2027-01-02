package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The end to end test of the split of a merge on PostgreSQL (ADR-0255): two sources report a server with one management address, a person decides the two are one thing,
// the merge is reverted, and the sources are read again. One server runs from the first step to the last. The sources, their rows and the names are made up and nothing
// reaches past the loopback. Every helper they add starts with spl.

// splAPI is a fake HTTP source on the loopback: it answers the lines of the path it was given, as JSON lines, to the token it expects.
type splAPI struct {
	srv   *httptest.Server
	mu    sync.Mutex
	lines map[string]string
}

func splNewAPI(t *testing.T, token string) *splAPI {
	t.Helper()
	a := &splAPI{lines: map[string]string{}}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		body, ok := a.lines[strings.TrimPrefix(r.URL.Path, "/v1")]
		a.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+token || !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(a.srv.Close)
	return a
}

// set gives the lines a path answers from the next read on.
func (a *splAPI) set(path string, lines ...string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lines[path] = strings.Join(lines, "\n") + "\n"
}

func (a *splAPI) hostPort() string {
	return "127.0.0.1:" + strconv.Itoa(a.srv.Listener.Addr().(*net.TCPAddr).Port)
}

// splServer is a server of two sources, src_a (which keys its servers by the manufacturer and the serial number) and src_b (which keys them by a system uuid and has its push
// open), and the database it runs on.
type splServer struct {
	*irwServer
	clock *kernel.ManualClock
	a, b  *splAPI
	db    *sql.DB
	dsn   string
	// c is the third source, for the tests that have one (splStartWith); r is the rig whose folder holds the definitions
	c *splAPI
	r *srkRig
	// args are the flags the server was started with, to start it again
	args []string
}

const (
	splSourceA = `{"version":1,"id":"src_a","adapter":"http","connection":{"base_url":%q,"auth":{"kind":"bearer","credential":{"secret_id":"sec_a"}}},
	  "datasets":[{"id":"ds_servers","request":{"path":"/servers"},"response_format":"json_lines","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"serial_number"},{"name":"manufacturer"},{"name":"ip"}]}]}`
	// splSourceB reads, besides its servers, the racks they stand in and the management controllers that are part of them; the tests that do not use those datasets leave them out.
	splSourceB = `{"version":1,"id":"src_b","adapter":"http","push":{"enabled":true},"connection":{"base_url":%q,"auth":{"kind":"bearer","credential":{"secret_id":"sec_b"}}},
	  "datasets":[{"id":"ds_servers","request":{"path":"/servers"},"response_format":"json_lines","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"uuid"},{"name":"ip"},{"name":"host"},{"name":"rf"},{"name":"rack"}]}%s]}`
	splDatasetsB = `,{"id":"ds_racks","request":{"path":"/racks"},"response_format":"json_lines","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"tag"}]},
	  {"id":"ds_bmcs","request":{"path":"/bmcs"},"response_format":"json_lines","natural_key":["bmc_id"],"columns":[{"name":"bmc_id"},{"name":"mfr"},{"name":"serial"},{"name":"mac"},{"name":"uuid"}]}`
	splFeedA = `{"id":"f_src_a","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"serial_number","column":"serial_number"},{"attribute":"primary_address","column":"ip"}],
	  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial_number"}],"priority":1}]}`
	splFeedB = `{"id":"f_src_b","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"system_uuid","column":"uuid"},{"attribute":"primary_address","column":"ip"},{"attribute":"hostname","column":"host"}],
	  "identity":[{"components":[{"property":"system_uuid","column":"uuid"}],"priority":1}]%s}`
	splFeedsB = `{"id":"f_rack","dataset":"ds_racks","object_type":"Rack","creates_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag","column":"tag"}],
	  "identity":[{"components":[{"property":"asset_tag","column":"tag"}],"priority":1}]},
	 {"id":"f_bmc","dataset":"ds_bmcs","object_type":"Bmc","creates_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"manufacturer","column":"mfr"},{"attribute":"serial_number","column":"serial"},{"attribute":"mac_address","column":"mac"}],
	  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]}`
	splLinksB = `,"links":[{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_src_b","columns":["rack"]},"to":{"feed":"f_rack","columns":["tag"]},"condition":"same_key","basis":"declared"},
	 {"id":"l_part","link_type":"PART_OF","from":{"feed":"f_bmc","columns":["uuid"]},"to":{"feed":"f_src_b","columns":["uuid"]},"condition":"same_key","basis":"declared"}]`
)

// splUp starts the server: both sources are defined and have their tokens, the one person of the server edits, approves and operates, and approves their own proposals. With
// links, the source src_b also reads racks and controllers, links its servers to the racks and gives its servers an identifier of the scheme redfish_system_id.
func splUp(t *testing.T, links bool) *splServer {
	t.Helper()
	return splStart(t, func(b *splAPI) (string, string) {
		if links {
			feed := fmt.Sprintf(splFeedB, `,"identifiers":[{"scheme":"redfish_system_id","column":"rf"}]`)
			return fmt.Sprintf(splSourceB, "http://"+b.hostPort()+"/v1", splDatasetsB), strings.TrimSuffix(impMapping("src_b", feed, splFeedsB), "}") + splLinksB + "}"
		}
		return fmt.Sprintf(splSourceB, "http://"+b.hostPort()+"/v1", ""), impMapping("src_b", fmt.Sprintf(splFeedB, ""))
	})
}

// splStart starts the server with the source src_b the function gives (its definition and its mapping).
func splStart(t *testing.T, definitionB func(b *splAPI) (source, mapping string)) *splServer {
	t.Helper()
	return splStartWith(t, definitionB, nil)
}

// splStartWith is splStart with a third source, src_c, that the function gives (its definition and its mapping) for the fake source it reads from.
func splStartWith(t *testing.T, definitionB func(b *splAPI) (source, mapping string), definitionC func(c *splAPI) (source, mapping string)) *splServer {
	t.Helper()
	a, b := splNewAPI(t, srkTok1), splNewAPI(t, srkTok2)
	r := srkNewRig(t)
	sourceB, mappingB := definitionB(b)
	defs := []struct{ source, mapping string }{
		{fmt.Sprintf(splSourceA, "http://"+a.hostPort()+"/v1"), impMapping("src_a", splFeedA)},
		{sourceB, mappingB},
	}
	var c *splAPI
	if definitionC != nil {
		c = splNewAPI(t, srkTok3)
		source, mapping := definitionC(c)
		defs = append(defs, struct{ source, mapping string }{source, mapping})
	}
	for _, d := range defs {
		if code, out, errOut := impImport(t, r.e.w, r.e.dataDir, d.source, d.mapping); code != exitOK {
			t.Fatalf("import: %d %s%s", code, out, errOut)
		}
	}
	r.srkPutToken("sec_a", "src_a", a.hostPort(), srkTok1)
	r.srkPutToken("sec_b", "src_b", b.hostPort(), srkTok2)
	if c != nil {
		r.srkPutToken("sec_c", "src_c", c.hostPort(), srkTok3)
	}
	s := splBoot(t, r)
	s.a, s.b, s.c = a, b, c
	return s
}

// splBoot starts the server on a new database for the definitions and the tokens the rig holds.
func splBoot(t *testing.T, r *srkRig) *splServer {
	t.Helper()
	dsn := pgstore.NewTestDatabase(t)
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	args := []string{"-store", "postgres", "-store-dsn-file", dsnFile(t, dsn), "-store-data-dir", r.e.dataDir, "-source-ingestion", "-secrets-key-file", r.keyFile,
		"-instance-name", "spl-owner-0", "-dev-roles", "viewer,editor,approver,operator,ingester,admin", "-solo-approval"}
	s, clock := splServe(t, args...)
	return &splServer{irwServer: s, clock: clock, db: db, dsn: dsn, r: r, args: args}
}

// splServe is irwServe with the clock of the server given back: the clock of these tests stands still, so the limit of the calls of an account (ADR-0184) never fills up
// again, and a test that makes a hundred calls would wait for ever. splCall moves it on.
func splServe(t *testing.T, args ...string) (*irwServer, *kernel.ManualClock) {
	t.Helper()
	d, listeners, cancel := apiDeps(map[string]string{"/dev-token": fakeToken}, nil)
	clock, ok := d.clock.(*kernel.ManualClock)
	if !ok {
		t.Fatal("the clock of the tests is a manual clock")
	}
	files := d.env.ReadFile
	d.env.ReadFile = func(path string) ([]byte, error) {
		if data, err := files(path); err == nil {
			return data, nil
		}
		return os.ReadFile(path)
	}
	d.open = systemOpen
	errFile, errText := logFile(t)
	s := &irwServer{errs: errText}
	done := make(chan int, 1)
	line := append([]string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token", "-dev-roles", "viewer,operator"}, args...)
	go func() { done <- execute(line, &bytes.Buffer{}, errFile, d) }()
	select {
	case ln := <-listeners:
		s.base = "http://" + ln.Addr().String()
	case code := <-done:
		t.Fatalf("the server exited with %d: %s", code, errText())
	case <-time.After(30 * time.Second):
		t.Fatalf("the server did not listen: %s", errText())
	}
	s.stop = sync.OnceFunc(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Error("the server did not stop")
		}
	})
	t.Cleanup(s.stop)
	return s, clock
}

// splServerA and splServerB are the lines the sources give of a server.
func splServerA(asset, serial, ip string) string {
	return fmt.Sprintf(`{"asset_id":%q,"serial_number":%q,"manufacturer":"Acme","ip":%q}`, asset, serial, ip)
}

func splServerB(asset, uuid, ip, host string) string {
	return fmt.Sprintf(`{"asset_id":%q,"uuid":%q,"ip":%q,"host":%q}`, asset, uuid, ip, host)
}

// splCall is a call of the test that waits as long as the server says when it answers too many requests (the calls of an account are limited, ADR-0184).
func (s *splServer) splCall(t *testing.T, method, path, key, body string) irwAnswer {
	t.Helper()
	for i := 0; i < 60; i++ {
		_, _ = s.clock.Advance(200 * time.Millisecond)
		a := s.irwCall(t, method, path, key, body)
		if a.status != http.StatusTooManyRequests {
			return a
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("%s %s: the server kept answering that it had too many requests", method, path)
	return irwAnswer{}
}

var splKey atomic.Int64 // the tests run beside each other (pgconn.TestInParallel)

func splKeyOf(what string) string {
	return "spl-" + what + "-" + strconv.FormatInt(1000+splKey.Add(1), 10)
}

// splRun reads a source once, as a run of the whole source, and gives the answer of the run when it is over. It accepts the safeguards a changed definition raises. It fails
// the test for a run that did not succeed.
func (s *splServer) splRun(t *testing.T, source string) irwAnswer {
	t.Helper()
	a := s.splCall(t, http.MethodPost, "/v1/sync-runs", splKeyOf("run"), `{"kg":"main","source_id":"`+source+`","accept":["first_apply","definitions_changed"]}`)
	done := s.splAwait(t, irwRunID(t, a))
	if irwAt(done.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the run of %s did not succeed: %s", source, done.text)
	}
	return done
}

// splAwait waits until the run is over and gives its answer.
func (s *splServer) splAwait(t *testing.T, id string) irwAnswer {
	t.Helper()
	var a irwAnswer
	for i := 0; i < 600; i++ {
		a = s.splCall(t, http.MethodGet, "/v1/sync-runs/"+id, "", "")
		if stage, _ := irwAt(a.doc, "data", "stage").(string); a.status == http.StatusOK && ingest.RunStage(stage).Over() {
			return a
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the run %s is not over: %s", id, a.text)
	return a
}

// splRunsOver says whether every run of a source is over.
func (s *splServer) splRunsOver(t *testing.T, source string) bool {
	t.Helper()
	a := s.splCall(t, http.MethodGet, "/v1/sync-runs?limit=100&filter[source_id][equals]="+source, "", "")
	list, _ := irwAt(a.doc, "data").([]any)
	if a.status != http.StatusOK || len(list) == 0 {
		t.Fatalf("the runs of %s: %d %s", source, a.status, a.text)
	}
	for _, x := range list {
		if stage, _ := irwAt(x, "stage").(string); !ingest.RunStage(stage).Over() {
			return false
		}
	}
	return true
}

// splRunClean reads a source and holds that the identification left nothing unresolved and that no record has a problem, but the kinds of problem it is given (a source
// that is read while its object is merged with another one sees a value of the other source in conflict with its own).
func (s *splServer) splRunClean(t *testing.T, source string, allowed ...string) {
	t.Helper()
	done := s.splRun(t, source)
	if n := irwAt(done.doc, "data", "report", "identify", "unresolved"); n != 0.0 {
		t.Errorf("the run of %s left %v records unresolved: %s", source, n, done.text)
	}
	problems, _ := irwAt(done.doc, "data", "report", "problems").([]any)
	for _, p := range problems {
		m, _ := p.(map[string]any)
		if code, _ := m["code"].(string); !slices.Contains(allowed, code) {
			t.Errorf("the run of %s has a problem: %v; the record problems: %s", source, p, s.splCall(t, http.MethodGet, "/v1/kgs/main/sources/"+source+"/record-problems", "", "").text)
		}
	}
	others, _ := irwAt(done.doc, "data", "report", "other_sources").([]any)
	for _, p := range others {
		m, _ := p.(map[string]any)
		if code, _ := m["code"].(string); !slices.Contains(allowed, code) {
			t.Errorf("the run of %s says of the other sources: %v", source, p)
		}
	}
}

// splObj is an object as the read of its id answers: the id it is, the id it was asked by when that was an old one, and the values with the record each came from.
type splObj struct {
	status int
	id     string
	from   string
	attrs  map[string]string
	refs   map[string]string
	idents []string
}

// splGet reads an object by its id.
func (s *splServer) splGet(t *testing.T, id string) splObj {
	t.Helper()
	a := s.splCall(t, http.MethodGet, "/v1/kgs/main/objects/"+id+"?include=attributes,identifiers", "", "")
	o := splObj{status: a.status, attrs: map[string]string{}, refs: map[string]string{}}
	if a.status != http.StatusOK {
		return o
	}
	o.id, _ = irwAt(a.doc, "data", "object", "object_id").(string)
	o.from, _ = irwAt(a.doc, "data", "resolved_from").(string)
	list, _ := irwAt(a.doc, "data", "attributes").([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		name := fmt.Sprint(m["name"])
		o.attrs[name], o.refs[name] = fmt.Sprint(m["value"]), fmt.Sprint(m["source_ref"])
	}
	list, _ = irwAt(a.doc, "data", "identifiers").([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		o.idents = append(o.idents, fmt.Sprint(m["scheme"])+"="+fmt.Sprint(m["value"]))
	}
	sort.Strings(o.idents)
	return o
}

// sources are the sources the values of an object came from.
func (o splObj) sources() string {
	seen := map[string]bool{}
	for _, ref := range o.refs {
		seen[strings.SplitN(ref, "/", 2)[0]] = true
	}
	var out []string
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// splIs holds that an id answers as the object it is, with the sources its values came from ("src_a" or "src_a,src_b") and the values ("name=value"; "name=" says it has none).
func (s *splServer) splIs(t *testing.T, what, id, sources string, values ...string) {
	t.Helper()
	o := s.splGet(t, id)
	if o.status != http.StatusOK || o.id != id || o.from != "" {
		t.Errorf("%s: the id %s answered %d as %s (asked by %q)", what, id, o.status, o.id, o.from)
		return
	}
	if got := o.sources(); got != sources {
		t.Errorf("%s: the values of %s came from %q, wanted %q: %v", what, id, got, sources, o.refs)
	}
	for _, v := range values {
		name, want, _ := strings.Cut(v, "=")
		if got, ok := o.attrs[name]; (want == "" && ok) || (want != "" && got != want) {
			t.Errorf("%s: %s of %s is %q (it has one: %v), wanted %q", what, name, id, got, ok, want)
		}
	}
}

// splIsMerged holds that an old id answers as the survivor and says it was asked by the old id.
func (s *splServer) splIsMerged(t *testing.T, what, old, survivor string) {
	t.Helper()
	if o := s.splGet(t, old); o.status != http.StatusOK || o.id != survivor || o.from != old {
		t.Errorf("%s: the old id %s answered %d as %s (asked by %q), wanted %s", what, old, o.status, o.id, o.from, survivor)
	}
}

// splServers are the live physical servers of the KG, by the name they show.
func (s *splServer) splServers(t *testing.T) map[string]string { return s.splList(t, "PhysicalServer") }

// splList are the live objects of a type, by the name they show.
func (s *splServer) splList(t *testing.T, objectType string) map[string]string {
	t.Helper()
	a := s.splCall(t, http.MethodPost, "/v1/kgs/main/objects:search", "", `{"object_type":"`+objectType+`","shape":"items","limit":100}`)
	if a.status != http.StatusOK {
		t.Fatalf("the list of %s: %d %s", objectType, a.status, a.text)
	}
	out := map[string]string{}
	list, _ := irwAt(a.doc, "data").([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		name, _ := m["display_name"].(string)
		out[name], _ = m["object_id"].(string)
	}
	return out
}

// splCount is how many live objects of a type the KG has: unlike splList it counts two objects that show one name as two.
func (s *splServer) splCount(t *testing.T, objectType string) int {
	t.Helper()
	a := s.splCall(t, http.MethodPost, "/v1/kgs/main/objects:search", "", `{"object_type":"`+objectType+`","shape":"items","limit":100}`)
	list, _ := irwAt(a.doc, "data").([]any)
	return len(list)
}

// splWait polls until the condition holds, as a client that waits for a worker does; every is called now and then while it waits.
func splWait(t *testing.T, what string, every func(), done func() bool) {
	t.Helper()
	for i := 0; i < 90; i++ {
		if done() {
			return
		}
		if every != nil && i%10 == 0 {
			every()
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("it did not come to be: %s", what)
}

// splCandidate waits for the candidate of two objects (the scan runs after a run ends) and gives its id.
func (s *splServer) splCandidate(t *testing.T, a, b string) string {
	t.Helper()
	var id string
	splWait(t, "a candidate of the two servers", nil, func() bool {
		r := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates?limit=50", "", "")
		list, _ := irwAt(r.doc, "data").([]any)
		for _, x := range list {
			c, _ := x.(map[string]any)
			objs, _ := c["objects"].([]any)
			ids := map[string]bool{}
			for _, o := range objs {
				ids[fmt.Sprint(o.(map[string]any)["object_id"])] = true
			}
			if ids[a] && ids[b] {
				id, _ = c["candidate_id"].(string)
				return true
			}
		}
		return false
	})
	return id
}

// splEvent is an entry of the identity history as the list tells it.
type splEvent struct{ id, kind, retired, into string }

// splEvents is the identity history, the newest first; it also holds that each event read alone is the event of the list.
func (s *splServer) splEvents(t *testing.T) []splEvent {
	t.Helper()
	a := s.splCall(t, http.MethodGet, "/v1/kgs/main/identity-events?limit=100", "", "")
	if a.status != http.StatusOK {
		t.Fatalf("the identity events: %d %s", a.status, a.text)
	}
	var out []splEvent
	list, _ := irwAt(a.doc, "data").([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		e := splEvent{id: fmt.Sprint(m["event_id"]), kind: fmt.Sprint(m["kind"]), retired: fmt.Sprint(irwAt(m, "retired", "object_id")), into: fmt.Sprint(irwAt(m, "into", "object_id"))}
		out = append(out, e)
	}
	return out
}

// splKinds are the kinds of the events of the identity history from the oldest to the newest, with the first characters of the two ids of each.
func splKinds(list []splEvent) string {
	var out []string
	for i := len(list) - 1; i >= 0; i-- {
		out = append(out, list[i].kind+":"+list[i].retired[4:12]+">"+list[i].into[4:12])
	}
	return strings.Join(out, " ")
}

// splApplied asks the worker for the decisions to be put in line with the KG and waits until the history of identity has n events of a kind.
func (s *splServer) splApplied(t *testing.T, kind string, n int) {
	t.Helper()
	s.splAppliedOf(t, "PhysicalServer", kind, n)
}

// splAppliedOf is splApplied for the decisions about the objects of a type.
func (s *splServer) splAppliedOf(t *testing.T, objectType, kind string, n int) {
	t.Helper()
	ask := func() {
		s.splCall(t, http.MethodPost, "/v1/kgs/main/duplicate-scans:rescan", splKeyOf("rescan"), `{"object_type":"`+objectType+`"}`)
	}
	ask()
	defer func() {
		if t.Failed() {
			r := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates?limit=50", "", "")
			t.Logf("the candidates: %s", r.text)
			if list, _ := irwAt(r.doc, "data").([]any); len(list) > 0 {
				c, _ := list[0].(map[string]any)
				d := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+fmt.Sprint(c["candidate_id"]), "", "")
				t.Logf("the candidate: %s", d.text)
			}
		}
	}()
	splWait(t, fmt.Sprintf("%d events of %s", n, kind), ask, func() bool {
		c := 0
		for _, e := range s.splEvents(t) {
			if e.kind == kind {
				c++
			}
		}
		return c >= n && s.splComputed(t)
	})
}

// splComputed says whether every decision that changed was computed: a pair is marked as applying until the run that computes it has ended (ADR-0266).
func (s *splServer) splComputed(t *testing.T) bool {
	t.Helper()
	var left int
	if err := s.db.QueryRow(`SELECT count(*) FROM dup_result WHERE state = 'applying'`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	return left == 0
}

// splDecide proposes the decision about the pair of a candidate; the server approves a proposal of its one person, so the answer says it is merged.
func (s *splServer) splDecide(t *testing.T, candidate, verdict, survivor string) {
	t.Helper()
	body := `{"verdict":"` + verdict + `","reason":"the same chassis, read twice"`
	if survivor != "" {
		body += `,"survivor":"` + survivor + `"`
	}
	a := s.splCall(t, http.MethodPost, "/v1/kgs/main/duplicate-candidates/"+candidate+":propose", splKeyOf("decide"), body+`}`)
	if a.status != http.StatusCreated || irwAt(a.doc, "data", "state") != "merged" {
		t.Fatalf("the decision: %d %s", a.status, a.text)
	}
}

// splRevert reverts the newest merge of an object that went into another, as a proposal that the one person of the server merges.
func (s *splServer) splRevert(t *testing.T, retired string) {
	t.Helper()
	if a := s.splRevertWith(t, retired, ""); a.status != http.StatusCreated {
		t.Fatalf("the revert of %s: %d %s", retired, a.status, a.text)
	}
}

// splRevertWith asks to revert the newest merge of an object with the body the key assignments make (empty for none), and gives the answer whatever it is.
func (s *splServer) splRevertWith(t *testing.T, retired, assignments string) irwAnswer {
	t.Helper()
	body := `{"reason":"two chassis after all"}`
	if assignments != "" {
		body = `{"reason":"two chassis after all","key_assignments":` + assignments + `}`
	}
	for _, e := range s.splEvents(t) {
		if e.kind == "merge" && e.retired == retired {
			return s.splCall(t, http.MethodPost, "/v1/kgs/main/identity-events/"+e.id+":revert", splKeyOf("revert"), body)
		}
	}
	t.Fatalf("no merge event of %s to revert: %v", retired, s.splEvents(t))
	return irwAnswer{}
}

// [REQ-1930] [REQ-1931] [REQ-1932] [REQ-1933] [REQ-1934] [REQ-1935] [REQ-1936] [REQ-1937] [REQ-1938] [REQ-1939] [REQ-104]
// Two sources report a server with one management address. A person decides they are one thing and the merge is reverted. Then the sources are read again, by a run, by
// a change of a stream and by a trial: each server is read into the object it was split off as and the other keeps the values of its own source. The old id of a merged
// object answers as the survivor while it is merged and as itself when it is not. A second merge and a second split do the same. The identity history lists each of them.
func TestSplASplitServerIsReadAgainIntoItself(t *testing.T) {
	s := splUp(t, false)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h1.example.test"))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idS, idR := ids["a-1"], ids["b-1"]
	if len(ids) != 2 || idS == "" || idR == "" {
		t.Fatalf("the two servers: %v", ids)
	}
	candidate := s.splCandidate(t, idS, idR)
	s.splIs(t, "before the merge", idS, "src_a", "name=a-1", "primary_address=192.0.2.10", "system_uuid=")
	s.splIs(t, "before the merge", idR, "src_b", "name=b-1", "system_uuid=uuid-1", "hostname=h1.example.test", "serial_number=")

	// the two are one thing
	s.splDecide(t, candidate, "same", idS)
	s.splApplied(t, "merge", 1)
	s.splIsMerged(t, "merged", idR, idS)
	s.splIs(t, "merged", idS, "src_a,src_b", "name=a-1", "system_uuid=uuid-1", "hostname=h1.example.test")
	if got := s.splServers(t); len(got) != 1 || got["a-1"] != idS {
		t.Fatalf("one server is live: %v", got)
	}
	if got := splKinds(s.splEvents(t)); got != "merge:"+idR[4:12]+">"+idS[4:12] {
		t.Fatalf("the history of identity: %s", got)
	}

	// the merge is reverted and the objects are split
	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	s.splIs(t, "split", idR, "src_b", "name=b-1", "system_uuid=uuid-1")
	s.splIs(t, "split", idS, "src_a", "name=a-1", "primary_address=192.0.2.10", "system_uuid=", "hostname=")
	if got := s.splServers(t); len(got) != 2 {
		t.Errorf("two servers are live: %v", got)
	}
	if got := splKinds(s.splEvents(t)); got != "merge:"+idR[4:12]+">"+idS[4:12]+" split:"+idR[4:12]+">"+idS[4:12] {
		t.Errorf("the history of identity: %s", got)
	}

	t.Run("the source of the split-off server is read again", func(t *testing.T) {
		s.splRunClean(t, "src_b")
		s.splIs(t, "after the read of src_b", idR, "src_b", "name=b-1", "system_uuid=uuid-1", "hostname=h1.example.test")
		s.splIs(t, "after the read of src_b", idS, "src_a", "name=a-1", "system_uuid=", "hostname=")
		if got := s.splServers(t); len(got) != 2 || got["b-1"] != idR || got["a-1"] != idS {
			t.Errorf("the servers: %v", got)
		}
	})
	t.Run("both sources are read again", func(t *testing.T) {
		s.splRunClean(t, "src_a")
		s.splRunClean(t, "src_b")
		s.splIs(t, "after the read of both", idR, "src_b", "name=b-1", "system_uuid=uuid-1", "hostname=h1.example.test")
		s.splIs(t, "after the read of both", idS, "src_a", "name=a-1", "primary_address=192.0.2.10", "system_uuid=", "hostname=")
		if got := s.splServers(t); len(got) != 2 {
			t.Errorf("the servers: %v", got)
		}
	})
	t.Run("a value that changed is read into the server of its source", func(t *testing.T) {
		s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h2.example.test"))
		s.splRunClean(t, "src_b")
		s.splIs(t, "after a change of src_b", idR, "src_b", "hostname=h2.example.test")
		s.splIs(t, "after a change of src_b", idS, "src_a", "hostname=", "system_uuid=")
		s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.11"))
		s.splRunClean(t, "src_a")
		s.splIs(t, "after a change of src_a", idS, "src_a", "primary_address=192.0.2.11", "hostname=")
		s.splIs(t, "after a change of src_a", idR, "src_b", "primary_address=192.0.2.10", "hostname=h2.example.test")
		s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
		s.splRunClean(t, "src_a")
	})
	t.Run("a change of the stream is read into the server of its source", func(t *testing.T) {
		event := `[{"event_id":"spl-event-0001","record":` + splServerB("b-1", "uuid-1", "192.0.2.10", "h3.example.test") + `}]`
		a := s.splCall(t, http.MethodPost, "/v1/sources/src_b/datasets/ds_servers/change-events", "", event)
		if a.status != http.StatusAccepted {
			t.Fatalf("the push: %d %s", a.status, a.text)
		}
		// the value shows before its run is over (the run cleans up after it applies), and a run or a trial of the source is refused until it is
		splWait(t, "the change of the stream is applied and its run is over", nil, func() bool {
			return s.splGet(t, idR).attrs["hostname"] == "h3.example.test" && s.splRunsOver(t, "src_b")
		})
		s.splIs(t, "after the stream", idR, "src_b", "name=b-1", "hostname=h3.example.test")
		s.splIs(t, "after the stream", idS, "src_a", "hostname=", "system_uuid=")
		if got := s.splServers(t); len(got) != 2 {
			t.Errorf("the servers after the stream: %v", got)
		}
		s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h3.example.test"))
		s.splRunClean(t, "src_b")
	})
	t.Run("a trial of the source reads the split-off server as itself", func(t *testing.T) {
		item := `{"kind":"mapping","name":"src_b","body":` + impMapping("src_b", fmt.Sprintf(splFeedB, "")) + `}`
		a := s.splCall(t, http.MethodPost, "/v1/trial-ingests", splKeyOf("trial"), `{"kg":"main","source_id":"src_b","candidate":{"items":[`+item+`]}}`)
		if a.status != http.StatusAccepted {
			t.Fatalf("the start of a trial: %d %s", a.status, a.text)
		}
		var done irwAnswer
		for i := 0; i < 400; i++ {
			done = s.splCall(t, http.MethodGet, "/v1/trial-ingests/"+irwRunID(t, a), "", "")
			if stage, _ := irwAt(done.doc, "data", "stage").(string); stage == "succeeded" || stage == "failed" || stage == "canceled" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if irwAt(done.doc, "data", "stage") != "succeeded" {
			t.Fatalf("the trial: %s", done.text)
		}
		if n := irwAt(done.doc, "data", "possible_overlaps_total"); n != 0.0 {
			t.Errorf("the trial found %v overlaps with the server of the other source: %s", n, done.text)
		}
		if n := irwAt(done.doc, "data", "report", "identify", "unresolved"); n != 0.0 {
			t.Errorf("the trial left %v records unresolved: %s", n, done.text)
		}
		if n := irwAt(done.doc, "data", "report", "identify", "new_objects"); n != 0.0 {
			t.Errorf("the trial makes %v new objects: %s", n, done.text)
		}
		if n := irwAt(done.doc, "data", "report", "diff", "rows"); n != 0.0 {
			t.Errorf("the trial changes %v rows of the KG: %s", n, done.text)
		}
	})

	t.Run("a second merge and a second split", func(t *testing.T) {
		candidate := s.splCandidate(t, idS, idR)
		s.splDecide(t, candidate, "same", idS)
		s.splApplied(t, "merge", 2)
		s.splIsMerged(t, "merged again", idR, idS)
		s.splIs(t, "merged again", idS, "src_a,src_b", "name=a-1", "hostname=h3.example.test")
		// the sources are read while the two are one thing, and a value of the source that was absorbed changes
		s.splRunClean(t, "src_b", "source_conflict")
		s.splRunClean(t, "src_a", "source_conflict")
		s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h4.example.test"))
		s.splRunClean(t, "src_b", "source_conflict")
		s.splIsMerged(t, "read while merged", idR, idS)
		s.splIs(t, "read while merged", idS, "src_a,src_b", "hostname=h4.example.test")
		if got := s.splServers(t); len(got) != 1 {
			t.Errorf("one server is live: %v", got)
		}
		s.splRevert(t, idR)
		s.splApplied(t, "split", 2)
		s.splIs(t, "split again", idR, "src_b", "name=b-1", "system_uuid=uuid-1")
		s.splIs(t, "split again", idS, "src_a", "name=a-1", "system_uuid=", "hostname=")
		s.splRunClean(t, "src_b")
		s.splRunClean(t, "src_a")
		s.splIs(t, "read again after the second split", idR, "src_b", "name=b-1", "system_uuid=uuid-1", "hostname=h4.example.test")
		s.splIs(t, "read again after the second split", idS, "src_a", "name=a-1", "system_uuid=", "hostname=")
		if got := s.splServers(t); len(got) != 2 {
			t.Errorf("two servers are live: %v", got)
		}
		pair := idR[4:12] + ">" + idS[4:12]
		if got, want := splKinds(s.splEvents(t)), strings.Join([]string{"merge:" + pair, "split:" + pair, "merge:" + pair, "split:" + pair}, " "); got != want {
			t.Errorf("the history of identity: %s, wanted %s", got, want)
		}
	})
}
