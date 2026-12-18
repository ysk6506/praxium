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
	// refuses makes the check of an overlay (:validate) answer that its document is not right.
	refuses bool
	// repeated makes every proposal the answer of a change that was open already: the proposal p-0, marked already_proposed.
	repeated bool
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
	// the answer of the branch routes carries what is still needed inside the risk, and the routes of the type overlays at the top
	nested := `{"proposal_id":"p-1","state":"in_review","risk":{"grade":"R3","approval_requirements":{"complete":false,"missing":[{"requirement":"role","count":1,"message":"one of the approvals has to be given by a person who holds the role admin as well as the role that approves"}]}}}`
	if s.repeated {
		review = strings.Replace(review, `"proposal_id":"p-1"`, `"proposal_id":"p-0","already_proposed":true`, 1)
		nested = strings.Replace(nested, `"proposal_id":"p-1"`, `"proposal_id":"p-0","already_proposed":true`, 1)
	}
	switch {
	case strings.HasSuffix(r.URL.Path, ":request-review"):
		answer(200, nested)
	case r.Method == http.MethodGet && r.URL.Path == "/v1/type-overlays":
		var rows []string
		for path, etag := range s.held {
			if name, ok := strings.CutPrefix(path, "/v1/type-overlays/"); ok {
				tag, _ := json.Marshal(etag)
				rows = append(rows, `{"item_id":"ov.`+name+`","name":"A type","etag":`+string(tag)+`}`)
			}
		}
		answer(200, "["+strings.Join(rows, ",")+"]")
	case strings.HasSuffix(r.URL.Path, ":validate") && s.refuses:
		answer(200, `{"valid":false,"problems":[{"pointer":"/properties/0","code":"type_overlay.breaking_change","message":"the type of a property changes"}]}`)
	case strings.HasSuffix(r.URL.Path, ":validate"):
		answer(200, `{"valid":true,"problems":[]}`)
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
	want := []string{"GET /v1/source-definitions/src_dsv", "GET /v1/mapping-definitions/src_dsv", "POST /v1/branches", "POST /v1/branches/b-1/items:batch", "POST /v1/proposals/p-1:request-review", "GET /v1/proposals/p-1"}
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

// [REQ-1856] A command that is run again with the same files finds its proposal open already: "ingest import" and "model apply" say "already proposed: <id>" with what the
// proposal still needs, in the same words as for a proposal they opened, and they open nothing more (the server answers with the proposal that holds the changes).
func TestDsvACommandRunAgainSaysTheProposalIsOpenAlready(t *testing.T) {
	d := modelWiring(t)
	srv := &dsvServer{repeated: true, held: map[string]string{}}
	hs := httptest.NewServer(srv)
	defer hs.Close()
	s, m := impFiles(t, impSource("src_dsv", "servers"), impMapping("", impFeed("f1", "servers")))
	code, out, errOut := impRun(t, d, "-endpoint", hs.URL, "-token", fakeToken, "-source", s, "-mapping", m)
	if code != exitOK || !strings.Contains(out, "already proposed: p-0 is in review, risk grade R3") || !strings.Contains(out, "still needed: one of the approvals") || strings.Contains(out, "proposal p-1") {
		t.Fatalf("ingest import run again: %d\n%s%s", code, out, errOut)
	}
	code, out, errOut = modelCmd(t, d, "apply", "-file", writeModelFile(t, orgModel), "-endpoint", hs.URL, "-token", fakeToken)
	if code != exitOK || !strings.Contains(out, "the overlays of the file (one proposal): already proposed: p-0 is in review, risk grade R3") || !strings.Contains(out, "still needed: one of the approvals") {
		t.Fatalf("model apply run again: %d\n%s%s", code, out, errOut)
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

// [REQ-1846] [REQ-1847] [REQ-1903] model apply with a server named and no data folder has the server check every overlay of the file first, then sends them as one batch
// proposal: a new one is created, one the server holds is replaced by its tag, one the file leaves out is removed by its tag (before any other change), and the one proposal
// is said.
func TestDsvAModelApplyOverAServerSendsTheOverlaysAsProposals(t *testing.T) {
	d := modelWiring(t)
	srv := &dsvServer{held: map[string]string{}}
	hs := httptest.NewServer(srv)
	defer hs.Close()
	file := writeModelFile(t, orgModel)
	code, out, errOut := modelCmd(t, d, "apply", "-file", file, "-endpoint", hs.URL, "-token", fakeToken)
	if got, want := strings.Join(srv.paths(), "|"), "POST /v1/type-overlays:validate|GET /v1/type-overlays|GET /v1/type-overlays/ot.physical_server|POST /v1/type-overlays:batch"; code != exitOK || got != want {
		t.Fatalf("a new overlay is checked, then created: %d %s\n%s%s", code, got, out, errOut)
	}
	if !strings.Contains(out, "the overlays of the file (one proposal): proposal p-1 is in review, risk grade R3") || strings.Contains(out, "not removed through a server") {
		t.Fatalf("the answer:\n%s", out)
	}
	srv.calls = nil
	srv.held["/v1/type-overlays/ot.physical_server"] = `"r3"`
	if code, out, errOut = modelCmd(t, d, "apply", "-file", file, "-endpoint", hs.URL, "-token", fakeToken); code != exitOK || len(srv.calls) != 4 ||
		srv.calls[3].method != "POST" || srv.calls[3].path != "/v1/type-overlays:batch" || !strings.Contains(srv.calls[3].body, `"target":"ot.physical_server"`) || !strings.Contains(srv.calls[3].body, `"if_match":"\"r3\""`) {
		t.Fatalf("an overlay the server holds is replaced by its tag: %d %v\n%s%s", code, srv.calls, out, errOut)
	}
	srv.calls = nil
	srv.held["/v1/type-overlays/ot.site"] = `"r7"`
	if code, out, errOut = modelCmd(t, d, "apply", "-file", file, "-endpoint", hs.URL, "-token", fakeToken); code != exitOK {
		t.Fatalf("an overlay the file leaves out: %d\n%s%s", code, out, errOut)
	}
	want := "POST /v1/type-overlays:validate|GET /v1/type-overlays|GET /v1/type-overlays/ot.physical_server|POST /v1/type-overlays:batch"
	body := srv.calls[len(srv.calls)-1].body
	remove, put := strings.Index(body, `"op":"remove"`), strings.Index(body, `"op":"put"`)
	if got := strings.Join(srv.paths(), "|"); got != want || remove < 0 || put < remove || !strings.Contains(body, `"target":"ot.site"`) || !strings.Contains(body, `"if_match":"\"r7\""`) ||
		!strings.Contains(out, "(one proposal): proposal p-1 is in review, risk grade R3") {
		t.Fatalf("an overlay the file leaves out is removed by its tag, first, in the one batch:\n%s\n%s\n%s", got, body, out)
	}
	srv.calls = nil
	if code, _, errOut = modelCmd(t, d, "apply", "-file", writeModelFile(t, `{"format":"praxium-org-model","version":1,"overlays":[{"type":"NoSuchType","properties":[]}]}`), "-endpoint", hs.URL); code == exitOK || len(srv.calls) != 0 {
		t.Fatalf("a file that is wrong sends nothing: %v %s", srv.calls, errOut)
	}
}

// [REQ-1847] A file that the server refuses (it checks every overlay against what it holds) sends nothing: no removal and no change is proposed, and the reason is said.
func TestDsvAFileTheServerRefusesSendsNothing(t *testing.T) {
	d := modelWiring(t)
	srv := &dsvServer{held: map[string]string{"/v1/type-overlays/ot.site": `"r7"`}, refuses: true}
	hs := httptest.NewServer(srv)
	defer hs.Close()
	code, out, errOut := modelCmd(t, d, "apply", "-file", writeModelFile(t, orgModel), "-endpoint", hs.URL, "-token", fakeToken)
	if code != exitFailure || !strings.Contains(out, "refused by the server: /properties/0 the type of a property changes") || !strings.Contains(errOut, "nothing was sent") {
		t.Fatalf("a file the server refuses: %d\n%s%s", code, out, errOut)
	}
	if got := strings.Join(srv.paths(), "|"); got != "POST /v1/type-overlays:validate" {
		t.Fatalf("nothing but the check is sent: %s", got)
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
