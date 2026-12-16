package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The commands that change the definitions go to a server as proposals when a server is named and no data folder (ADR-0252). Every helper starts with dsv.

type dsvCall struct{ method, path, body, ifMatch string }

// dsvServer answers the routes of a proposal as a server that holds nothing yet and puts every proposal in review at the grade R3.
type dsvServer struct {
	mu    sync.Mutex
	calls []dsvCall
	// held is the paths of the documents the server already holds, with their etag.
	held map[string]string
}

func (s *dsvServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.calls = append(s.calls, dsvCall{r.Method, r.URL.Path, string(raw), r.Header.Get("If-Match")})
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	answer := func(status int, data string) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"data":`+data+`,"meta":{}}`)
	}
	review := `{"proposal_id":"p-1","state":"in_review","risk":{"grade":"R3"},"approval_requirements":{"complete":false,"missing":[{"requirement":"role","count":1,"message":"one of the approvals has to be given by a person who holds the role admin as well as the role that approves"}]}}`
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/type-overlays/") || r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/source-definitions/") || r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/mapping-definitions/"):
		if etag, ok := s.held[r.URL.Path]; ok {
			tag, _ := json.Marshal(etag)
			answer(200, `{"item_id":"it-1","content_hash":"0000","etag":`+string(tag)+`}`)
			return
		}
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"status":404,"code":"not_found.resource","title":"Not found"}`)
	case r.URL.Path == "/v1/branches":
		answer(201, `{"branch":{"branch_id":"b-1","version":1},"proposal":{"proposal_id":"p-1"}}`)
	case strings.HasSuffix(r.URL.Path, "/items:batch"):
		answer(200, `{"branch":{"branch_id":"b-1","version":2},"proposal":{"proposal_id":"p-1"}}`)
	default:
		answer(202, review)
	}
}

func (s *dsvServer) paths() []string {
	var out []string
	for _, c := range s.calls {
		out = append(out, c.method+" "+c.path)
	}
	return out
}

// [REQ-1846] An import with a server named and no data folder sends the source and the mapping as one proposal and puts it in review; the answer says the grade and what
// is still needed, and no folder is written.
func TestDsvAnImportOverAServerIsOneProposal(t *testing.T) {
	d := modelWiring(t)
	srv := &dsvServer{}
	hs := httptest.NewServer(srv)
	defer hs.Close()
	s, m := impFiles(t, impSource("src_dsv", "servers"), impMapping("", impFeed("f1", "servers")))
	code, out, errOut := impRun(t, d, "-endpoint", hs.URL, "-token", fakeToken, "-source", s, "-mapping", m)
	if code != exitOK {
		t.Fatalf("import over a server: %d\n%s%s", code, out, errOut)
	}
	want := []string{"GET /v1/source-definitions/src_dsv", "GET /v1/mapping-definitions/src_dsv", "POST /v1/branches", "POST /v1/branches/b-1/items:batch", "POST /v1/proposals/p-1:request-review"}
	if got := strings.Join(srv.paths(), "|"); got != strings.Join(want, "|") {
		t.Fatalf("the calls:\n%s", got)
	}
	var batch struct {
		Changes []struct{ Kind, Name string } `json:"changes"`
	}
	if err := json.Unmarshal([]byte(srv.calls[3].body), &batch); err != nil || len(batch.Changes) != 2 || batch.Changes[0].Kind != "source" || batch.Changes[1].Kind != "mapping" {
		t.Fatalf("both documents are in the one proposal: %v %s", err, srv.calls[3].body)
	}
	for _, text := range []string{"proposal p-1 is in review, risk grade R3", "still needed: one of the approvals", "POST /v1/proposals/p-1:approve"} {
		if !strings.Contains(out, text) {
			t.Errorf("the answer lacks %q:\n%s", text, out)
		}
	}
}

// [REQ-1846] A data folder is still written directly, with a line that says it skipped the approval of a server; a command that names neither a folder nor a server is a
// usage error.
func TestDsvTheFolderIsWrittenDirectlyAndSaysSo(t *testing.T) {
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	code, out, errOut := impImport(t, d, dir, impSource("src_dsv", "servers"), impMapping("", impFeed("f1", "servers")))
	if code != exitOK || !strings.Contains(out, "stored D-1") || !strings.Contains(out, "wrote the data folder directly, without the risk grade and the approval") {
		t.Fatalf("a direct write: %d\n%s%s", code, out, errOut)
	}
	s, m := impFiles(t, impSource("src_dsv", "servers"), impMapping("", impFeed("f1", "servers")))
	if code, _, errOut = impRun(t, d, "-source", s, "-mapping", m); code != exitUsage || !strings.Contains(errOut, "needs -data-dir (or a server") {
		t.Fatalf("neither a folder nor a server: %d %s", code, errOut)
	}
}

// [REQ-1846] model apply with a server named and no data folder sends each overlay of the file to the server: a new one is created, one the server holds is replaced by its
// tag, and the proposal is said.
func TestDsvAModelApplyOverAServerSendsTheOverlaysAsProposals(t *testing.T) {
	d := modelWiring(t)
	srv := &dsvServer{held: map[string]string{}}
	hs := httptest.NewServer(srv)
	defer hs.Close()
	file := writeModelFile(t, orgModel)
	code, out, errOut := modelCmd(t, d, "apply", "-file", file, "-endpoint", hs.URL, "-token", fakeToken)
	if code != exitOK || len(srv.calls) != 2 || srv.calls[1].method != "POST" || srv.calls[1].path != "/v1/type-overlays" {
		t.Fatalf("a new overlay is created: %d %v\n%s%s", code, srv.paths(), out, errOut)
	}
	if !strings.Contains(out, "PhysicalServer: proposal p-1 is in review, risk grade R3") || !strings.Contains(out, "not removed through a server") {
		t.Fatalf("the answer:\n%s", out)
	}
	srv.calls = nil
	srv.held["/v1/type-overlays/ot.physical_server"] = `"r3"`
	if code, out, errOut = modelCmd(t, d, "apply", "-file", file, "-endpoint", hs.URL, "-token", fakeToken); code != exitOK || len(srv.calls) != 2 ||
		srv.calls[1].method != "PUT" || srv.calls[1].path != "/v1/type-overlays/ot.physical_server" || srv.calls[1].ifMatch != `"r3"` {
		t.Fatalf("an overlay the server holds is replaced by its tag: %d %v\n%s%s", code, srv.calls, out, errOut)
	}
	if code, _, errOut = modelCmd(t, d, "apply", "-file", writeModelFile(t, `{"format":"praxium-org-model","version":1,"overlays":[{"type":"NoSuchType","properties":[]}]}`), "-endpoint", hs.URL); code == exitOK {
		t.Fatalf("a file that is wrong sends nothing: %s", errOut)
	}
}

// [REQ-1845] The help of the server and of the two commands says what they do now: a server reads a file source from its input folder, the runs are confirmed and discarded
// over REST, and the definitions are changed through a server as proposals.
func TestDsvTheHelpSaysWhatTheServerDoesNow(t *testing.T) {
	_, help, _ := helpRun(t, "api", "serve", "-h")
	for _, old := range []string{"A file source is read with praxium ingest run, not by a server", "the REST routes that start\nthem are not there yet"} {
		if strings.Contains(help, old) {
			t.Errorf("the help still says %q", old)
		}
	}
	for _, now := range []string{"-source-inbox", ":confirm", ":discard", "/v1/secrets"} {
		if !strings.Contains(help, now) {
			t.Errorf("the help does not say %q", now)
		}
	}
	for _, args := range [][]string{{"ingest", "import", "--help"}, {"model", "apply", "--help"}} {
		if _, out, _ := helpRun(t, args...); !strings.Contains(out, "ADR-0252") && !strings.Contains(out, "proposal") {
			t.Errorf("%v does not say it sends a proposal:\n%s", args, out)
		}
	}
}
