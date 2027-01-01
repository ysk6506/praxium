package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// splPeople are the access tokens of the people of a production server: one edits (proposes and merges), one approves, one operates the sources, and the one that reads.
type splPeople struct{ editor, approver, operator string }

// splStartProduction starts the same two sources as splStart on a production server: no development subject, and a change of the definitions is approved by someone other than
// its author (ADR-0252). The person who edits, the one who approves and the one who operates the sources are three accounts of the server.
func splStartProduction(t *testing.T) (*splServer, splPeople) {
	t.Helper()
	a, b := splNewAPI(t, srkTok1), splNewAPI(t, srkTok2)
	r := srkNewRig(t)
	for _, d := range []struct{ source, mapping string }{
		{fmt.Sprintf(splSourceA, "http://"+a.hostPort()+"/v1"), impMapping("src_a", splFeedA)},
		{fmt.Sprintf(splSourceB, "http://"+b.hostPort()+"/v1", ""), impMapping("src_b", fmt.Sprintf(splFeedB, ""))},
	} {
		if code, out, errOut := impImport(t, r.e.w, r.e.dataDir, d.source, d.mapping); code != exitOK {
			t.Fatalf("import: %d %s%s", code, out, errOut)
		}
	}
	r.srkPutToken("sec_a", "src_a", a.hostPort(), srkTok1)
	r.srkPutToken("sec_b", "src_b", b.hostPort(), srkTok2)
	dsn := pgstore.NewTestDatabase(t)
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := []string{"-store", "postgres", "-store-dsn-file", dsnFile(t, dsn)}
	boot, _, stopBoot := apiDeps(nil, nil)
	defer stopBoot()
	boot.env.ReadFile = os.ReadFile
	code, out, errOut := athRun(t, boot, append([]string{"admin", "bootstrap", "-name", "root"}, store...)...)
	root := strings.TrimSpace(out)
	if code != exitOK || !athToken.MatchString(root) {
		t.Fatalf("bootstrap: %d %q %q", code, out, errOut)
	}
	d, listeners, cancel := apiDeps(nil, nil)
	clock, ok := d.clock.(*kernel.ManualClock)
	if !ok {
		t.Fatal("the clock of the tests is a manual clock")
	}
	read := d.env.ReadFile
	d.env.ReadFile = func(path string) ([]byte, error) {
		if data, err := read(path); err == nil {
			return data, nil
		}
		return os.ReadFile(path)
	}
	d.open = systemOpen
	errFile, errText := logFile(t)
	done := make(chan int, 1)
	line := append(append([]string{"api", "serve", "-addr", "127.0.0.1:0"}, store...), "-store-data-dir", r.e.dataDir, "-source-ingestion", "-secrets-key-file", r.keyFile, "-instance-name", "spl-owner-1")
	go func() { done <- execute(line, &bytes.Buffer{}, errFile, d) }()
	s := &irwServer{errs: errText}
	select {
	case ln := <-listeners:
		s.base = "http://" + ln.Addr().String()
	case code := <-done:
		t.Fatalf("the server exited with %d: %s", code, errText())
	case <-time.After(30 * time.Second):
		t.Fatalf("the server did not listen: %s", errText())
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Error("the server did not stop")
		}
	})
	person := func(name string, roles ...string) string {
		args := []string{"--endpoint", s.base, "--token", root, "admin", "user", "create", name}
		for _, role := range roles {
			args = append(args, "--role", role)
		}
		var o, e bytes.Buffer
		if code := execute(args, &o, &e, d); code != exitOK {
			t.Fatalf("create %s: %d %s", name, code, e.String())
		}
		o.Reset()
		e.Reset()
		if code := execute([]string{"--endpoint", s.base, "--token", root, "admin", "token", "create", "--owner", name, "--expires-in-days", "30", "--json"}, &o, &e, d); code != exitOK {
			t.Fatalf("token of %s: %d %s", name, code, e.String())
		}
		m := regexp.MustCompile(`"token": "([^"]+)"`).FindStringSubmatch(o.String())
		if m == nil {
			t.Fatalf("no token of %s in %s", name, o.String())
		}
		return m[1]
	}
	people := splPeople{editor: person("edda", "viewer", "editor"), approver: person("apel", "viewer", "approver"), operator: person("opal", "viewer", "operator")}
	s.token = people.operator
	return &splServer{irwServer: s, clock: clock, a: a, b: b, db: db, dsn: dsn}, people
}

// splTwoPeople asks for a change as the editor, has the approver approve it and the editor merge it, and gives the answer of the proposal. A proposal that the editor makes is
// not approved by the editor: the server answers that it waits for another person.
func (s *splServer) splTwoPeople(t *testing.T, p splPeople, path, body string) string {
	t.Helper()
	defer func() { s.token = p.operator }()
	s.token = p.editor
	a := s.splCall(t, http.MethodPost, path, splKeyOf("propose"), body)
	if a.status != http.StatusAccepted {
		t.Fatalf("the proposal at %s: %d %s", path, a.status, a.text)
	}
	id, _ := irwAt(a.doc, "data", "proposal_id").(string)
	if id == "" {
		t.Fatalf("the proposal has no id: %s", a.text)
	}
	if own := s.splCall(t, http.MethodPost, "/v1/proposals/"+id+":approve", splKeyOf("approve"), `{"content_hash":"`+s.splHashOf(t, id)+`"}`); own.status == http.StatusOK {
		t.Fatalf("the editor approved the proposal that the editor made: %s", own.text)
	}
	s.token = p.approver
	if ok := s.splCall(t, http.MethodPost, "/v1/proposals/"+id+":approve", splKeyOf("approve"), `{"content_hash":"`+s.splHashOf(t, id)+`"}`); ok.status != http.StatusOK || irwAt(ok.doc, "data", "state") != "approved" {
		t.Fatalf("the approval: %d %s", ok.status, ok.text)
	}
	s.token = p.editor
	if m := s.splCall(t, http.MethodPost, "/v1/proposals/"+id+":merge", splKeyOf("merge"), `{}`); m.status != http.StatusOK {
		t.Fatalf("the merge of the proposal: %d %s", m.status, m.text)
	}
	return id
}

// splHashOf is the content hash of a proposal, which an approval names.
func (s *splServer) splHashOf(t *testing.T, id string) string {
	t.Helper()
	a := s.splCall(t, http.MethodGet, "/v1/proposals/"+id, "", "")
	hash, _ := irwAt(a.doc, "data", "content_hash").(string)
	if a.status != http.StatusOK || hash == "" {
		t.Fatalf("read the proposal %s: %d %s", id, a.status, a.text)
	}
	return hash
}

// [REQ-1930] [REQ-1931] [REQ-1932] [REQ-1933] [REQ-1934] [REQ-1935] [REQ-1939]
// The defect that started it all, with the approval a production server asks for: an editor decides two servers are one thing and an approver approves, the merge is made; an
// editor asks to revert it and an approver approves, the merge is split; and the sources are read again. The split-off server is read into itself and the survivor keeps its own
// values: nothing disappears, and no run is needed for the values to be right.
func TestSplTheOriginalDefectIsFixedWithTheApprovalOfAnotherPerson(t *testing.T) {
	s, people := splStartProduction(t)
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

	s.splTwoPeople(t, people, "/v1/kgs/main/duplicate-candidates/"+candidate+":propose", `{"verdict":"same","reason":"the same chassis, read twice","survivor":"`+idS+`"}`)
	s.splApplied(t, "merge", 1)
	s.splIsMerged(t, "merged", idR, idS)
	s.splIs(t, "merged", idS, "src_a,src_b", "name=a-1", "system_uuid=uuid-1", "hostname=h1.example.test")

	// the source of the absorbed side reads another value while the two are one thing
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h2.example.test"))
	s.splRunClean(t, "src_b", "source_conflict")

	var merge splEvent
	for _, e := range s.splEvents(t) {
		if e.kind == "merge" && e.retired == idR {
			merge = e
		}
	}
	s.splTwoPeople(t, people, "/v1/kgs/main/identity-events/"+merge.id+":revert", `{"reason":"two chassis after all"}`)
	s.splApplied(t, "split", 1)
	s.splIs(t, "split", idR, "src_b", "name=b-1", "system_uuid=uuid-1", "hostname=h2.example.test")
	s.splIs(t, "split", idS, "src_a", "name=a-1", "primary_address=192.0.2.10", "system_uuid=", "hostname=")

	s.splRunClean(t, "src_b")
	s.splRunClean(t, "src_a")
	s.splIs(t, "read again", idR, "src_b", "name=b-1", "system_uuid=uuid-1", "hostname=h2.example.test")
	s.splIs(t, "read again", idS, "src_a", "name=a-1", "primary_address=192.0.2.10", "system_uuid=", "hostname=")
	if got := s.splServers(t); len(got) != 2 || got["b-1"] != idR || got["a-1"] != idS {
		t.Errorf("the servers: %v", got)
	}
}
