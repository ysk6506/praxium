package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the outcome of a run on a real server, on the command line and in a trial (ADR-0250): a run that fails says why in the words the same
// outcome gives to every reader, and the lines it could not read are named. The sources, the hosts (the loopback), the tokens and the rows are made up;
// nothing here reaches past the loopback. Every helper they add starts with wro.

// wroAPI is a fake API on the loopback whose first path segment says how it answers: forbidden is a 403, gone a 404, html an answer that is not JSON.
func wroAPI(t *testing.T) string {
	t.Helper()
	pgconn.TestInParallel(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/forbidden/"):
			http.Error(w, "no", http.StatusForbidden)
		case strings.HasPrefix(r.URL.Path, "/gone/"):
			http.Error(w, "no", http.StatusNotFound)
		case strings.HasPrefix(r.URL.Path, "/html/"):
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprint(w, "<html>sign in</html>")
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"items":[{"asset_id":"a1","serial_number":"SN-1","manufacturer":"Acme"}]}`)
		}
	}))
	t.Cleanup(srv.Close)
	return "127.0.0.1:" + strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)
}

// wroEnd waits until the run or the trial at the path is over, as a client does that obeys the answer "too many requests": the source that is refused is read
// again for some seconds, and a poll that is quicker than the limit of the calls gets no answer for the rest of the wait.
func (s *irwServer) wroEnd(t *testing.T, path string) irwAnswer {
	t.Helper()
	var a irwAnswer
	for i := 0; i < 200; i++ {
		a = s.irwCall(t, http.MethodGet, path, "", "")
		if stage, _ := irwAt(a.doc, "data", "stage").(string); a.status == http.StatusOK && (stage == "succeeded" || stage == "failed" || stage == "canceled") {
			return a
		}
		wait := 300 * time.Millisecond
		if a.status == http.StatusTooManyRequests {
			wait = 2 * time.Second
		}
		time.Sleep(wait)
	}
	t.Fatalf("%s is not over: %s", path, a.text)
	return a
}

// wroClosedPort is a host and a port on the loopback where nothing listens.
func wroClosedPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// wroSource is an http source of ds_servers at base, with no authentication (or the token of a secret), that reads a JSON answer.
func wroSource(id, base, secret string) string {
	auth := `{"kind":"none"}`
	if secret != "" {
		auth = fmt.Sprintf(`{"kind":"bearer","credential":{"secret_id":%q}}`, secret)
	}
	return fmt.Sprintf(`{"version":1,"id":%q,"adapter":"http","connection":{"base_url":%q,"auth":%s},
	  "datasets":[{"id":"ds_servers","request":{"path":"/servers"},"records_path":"items","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"serial_number"},{"name":"manufacturer"}]}]}`, id, base, auth)
}

// [REQ-1800] [REQ-1801] [REQ-1806]
// Real runs that fail, started over the routes of a real server: the source whose secret is not put in, whose port nobody listens at, that answers 403, 404 or a
// page that is not JSON. Each ends as failed, not as a stop of the safeguards that says nothing, with a code of its own, a fixed reason, and a cause that says
// the sub-code, where it went (host and port, no query) and the status or the secret by its name, never by its value.
func TestWroARunThatFailsOverTheRoutesOfARealServerSaysWhy(t *testing.T) {
	api, closed := wroAPI(t), wroClosedPort(t)
	r := srkNewRig(t)
	cases := []struct {
		id, base, secret, code, class string
		causeHas                      []string
	}{
		{"src_nosecret", "http://" + api + "/ok/v1", "sec_nope", "source_secret_unavailable", "config", []string{"secret_not_found", "secret sec_nope", "not put in yet"}},
		{"src_refused", "http://" + closed + "/v1", "", "source_connection_lost", "transient", []string{"connect_refused", closed}},
		{"src_forbidden", "http://" + api + "/forbidden/v1", "", "source_auth_failed", "config", []string{"auth_rejected", api, "status 403"}},
		{"src_gone", "http://" + api + "/gone/v1", "", "source_request_rejected", "config", []string{"http_status", api, "status 404"}},
		{"src_html", "http://" + api + "/html/v1", "", "source_response_format", "config", []string{"response_format", api, "not JSON"}},
	}
	for _, c := range cases {
		r.srkDefine(wroSource(c.id, c.base, c.secret), c.id)
	}
	r.srkPutToken("sec_other", "src_other", api, "tok-example-other") // the folder of the secrets and its key are made; the secret the first source names is not in it
	dsn := pgstore.NewTestDatabase(t)
	s := irwServe(t, "-store", "postgres", "-store-dsn-file", dsnFile(t, dsn), "-store-data-dir", r.e.dataDir, "-source-ingestion",
		"-secrets-key-file", r.keyFile, "-instance-name", "wro-owner-0")
	defer func() {
		if t.Failed() {
			t.Log(s.errs())
		}
	}()
	for i, c := range cases {
		a := s.irwCall(t, http.MethodPost, "/v1/sync-runs", fmt.Sprintf("wro-key-%04d", i+1), fmt.Sprintf(`{"kg":"main","source_id":%q,"accept":["first_apply"]}`, c.id))
		if a.status != http.StatusAccepted {
			t.Fatalf("%s: a start: %d %s", c.id, a.status, a.text)
		}
		done := s.wroEnd(t, "/v1/sync-runs/"+irwRunID(t, a))
		if irwAt(done.doc, "data", "stage") != "failed" || irwAt(done.doc, "data", "end", "code") != c.code || irwAt(done.doc, "data", "end", "class") != c.class {
			t.Errorf("%s ends as %s %s: %s", c.id, c.class, c.code, done.text)
			continue
		}
		cause, _ := irwAt(done.doc, "data", "end", "cause").(map[string]any)
		text, _ := cause["text"].(string)
		if cause["shown"] != true || cause["code"] != c.code {
			t.Errorf("%s: the cause: %v", c.id, cause)
		}
		for _, want := range c.causeHas {
			if !strings.Contains(text, want) {
				t.Errorf("%s: the cause lacks %q: %s", c.id, want, text)
			}
		}
		// the fixed reason every reader may see names neither the host nor the sub-code, and the cause holds no query
		reason, _ := irwAt(done.doc, "data", "end", "reason").(string)
		if reason == "" || strings.Contains(reason, api) || strings.Contains(reason, closed) || strings.Contains(reason, "secret sec_nope") || strings.Contains(text, "?") {
			t.Errorf("%s: the reason is %q and the cause %q", c.id, reason, text)
		}
	}
}

// [REQ-1800] [REQ-1801] [REQ-1807]
// A trial of a source that cannot be reached ends as a run does: failed, with the code of the failure and the cause with its sub-code and where it went; a trial that
// had its cause left out when the end of its run was taken (the cause is not in the end that the flow gives back) is the defect this keeps out.
func TestWroATrialOfASourceThatCannotBeReachedSaysWhyAsARunDoes(t *testing.T) {
	s := trlUp(t, false, "viewer,editor,operator")
	s.trlFirstRun(t)
	host := s.base[len("http://"):strings.Index(s.base, "/v1")]
	s.src.srv.Close() // nothing listens at the port of the source any more
	id, a := s.trlStart(t, "wro-key-trial", trlBody(trlMapping(), ""))
	if id == "" {
		t.Fatalf("a start: %d %s", a.status, a.text)
	}
	done := s.wroEnd(t, "/v1/trial-ingests/"+id)
	data := irAtMap(done.doc, "data")
	cause, _ := irwAt(data, "end", "cause").(map[string]any)
	text, _ := cause["text"].(string)
	if data["stage"] != "failed" || irwAt(data, "end", "code") != "source_connection_lost" || irwAt(data, "end", "class") != "transient" || cause["shown"] != true ||
		!strings.Contains(text, "connect_refused") || !strings.Contains(text, host) {
		t.Fatalf("a trial that failed: %s", done.text)
	}
	s.trlNoSchemas(t)
}

// wroFiles writes the files of the example with a racks file that has lines no row can be made of (the natural key is empty), and gives the arguments of the run.
func wroFiles(t *testing.T, r *irpRig, bad int, extra ...string) []string {
	t.Helper()
	var racks strings.Builder
	racks.WriteString("asset_id,rack_name,total_u\nRK-1001,rack-a,42\nRK-1002,rack-b,45\n")
	for i := 0; i < bad; i++ {
		fmt.Fprintf(&racks, ",bad-%d,1\n", i)
	}
	file := putFile(t, t.TempDir(), "racks.csv", []byte(racks.String()))
	args := r.irpArgs(extra...)
	for i, a := range args {
		if a == "ds_racks="+sampleDir+"sample/racks.csv" {
			args[i] = "ds_racks=" + file
		}
	}
	return args
}

// [REQ-1803] [REQ-1800]
// `ingest run` names the first three lines it could not read, with the place, the column and the code of the parser, and counts the rest; -json gives the
// outcome of the run (its end, with no cause for a run that succeeded) and the report with up to ten of them.
func TestWroTheCommandLineNamesTheLinesItCouldNotReadAndCountsTheRest(t *testing.T) {
	r := irpNew(t)
	code, out, errOut := r.irpExec(wroFiles(t, r, 6)...)
	if code != exitOK {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	if n := strings.Count(out, "  unreadable ds_racks line="); n != cliSampleLines {
		t.Errorf("%d lines are named, want %d:\n%s", n, cliSampleLines, out)
	}
	irpHas(t, "the output", out, "dataset ds_racks coverage=complete pages=1 records=2 unreadable=6 ", " code=missing_natural_key: ",
		"... 3 more lines of ds_racks that could not be read (6 in all;")
	if strings.Contains(out, "  cause:") {
		t.Errorf("a run that succeeded has no cause:\n%s", out)
	}
	r2 := irpNew(t)
	code, out, errOut = r2.irpExec(wroFiles(t, r2, 12, "-json")...)
	if code != exitOK || strings.Count(out, "\n") != 1 {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	var got struct {
		Stage string `json:"stage"`
		End   *struct {
			Class, Code, Reason *string
			Cause               any
		} `json:"end"`
		Warnings []any `json:"warnings"`
		Report   struct {
			Datasets []struct {
				Dataset    string
				Unreadable int
				Samples    *struct {
					Shown bool
					Count int
					Items []map[string]any
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	var racks int
	for i, d := range got.Report.Datasets {
		if d.Dataset == "ds_racks" {
			racks = i
		}
	}
	d := got.Report.Datasets[racks]
	if got.Stage != "succeeded" || got.End == nil || got.End.Cause != nil || got.Warnings == nil || len(got.Warnings) != 0 ||
		d.Unreadable != 12 || d.Samples == nil || !d.Samples.Shown || d.Samples.Count != 10 || len(d.Samples.Items) != 10 || d.Samples.Items[0]["code"] != "missing_natural_key" {
		t.Errorf("the outcome in -json: %+v\n%s", got, out)
	}
}

// [REQ-1803] [REQ-1801]
// A run of an http source that the source refuses ends as failed, and the command says why in a line: the cause with its sub-code, where it went and the status. With -json
// the end of the run holds the same cause as the REST answer does. The token the source was given is in no output.
func TestWroTheCommandLineSaysWhyARunFailedInTextAndInJSON(t *testing.T) {
	r := irpNew(t)
	src, mp := crdSource(t)
	tok := putFile(t, t.TempDir(), "token", []byte("wro-another-token-77\n"))
	args := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", src, "-mapping", mp, "-credential", "sec_crd.token=" + tok}
	code, out, errOut := r.irpExec(args...)
	if code == exitOK {
		t.Fatalf("a run that the source refused succeeded:\n%s", out)
	}
	irpHas(t, "the output", out, "end=failed code=source_auth_failed", "  cause: the source refused the credentials (401)", "(auth_rejected, 127.0.0.1:", ", status 401)")
	irpHas(t, "the message of the command", errOut, "ended as failed", "(cause: the source refused the credentials (401)")
	if strings.Contains(out+errOut, "wro-another-token-77") || strings.Contains(out+errOut, crdSecret) {
		t.Errorf("a token is in the output:\n%s\n%s", out, errOut)
	}
	code, out, errOut = r.irpExec(append(args, "-json")...)
	var got struct {
		Stage string `json:"stage"`
		Code  string `json:"code"`
		End   struct {
			Class string `json:"class"`
			Code  string `json:"code"`
			Cause struct {
				Code  string `json:"code"`
				Text  string `json:"text"`
				Shown bool   `json:"shown"`
			} `json:"cause"`
		} `json:"end"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil || code == exitOK {
		t.Fatalf("code %d: %v\n%s\n%s", code, err, out, errOut)
	}
	if got.Stage != "failed" || got.End.Code != "source_auth_failed" || got.End.Class != "config" || !got.End.Cause.Shown || got.End.Cause.Code != "source_auth_failed" ||
		!strings.Contains(got.End.Cause.Text, "auth_rejected") || !strings.Contains(got.End.Cause.Text, "status 401") {
		t.Errorf("the end in -json: %+v", got)
	}
}

// [REQ-1804]
// A copy into FalkorDB that fails after a run that succeeded is a warning of the outcome with its cause: a line of the text, and an item of warnings in -json. The password
// is in no output, and the run still ends as succeeded.
func TestWroAFailedCopyIntoFalkorDBIsAWarningThatHasItsCause(t *testing.T) {
	r := irpNew(t)
	f := falkorsink.NewFake(t, "", fkoPassword)
	f.SetFault(func(args []string) string {
		if args[0] == "GRAPH.QUERY" && strings.Contains(args[2], "MERGE") {
			return "ERR Out of memory with password=" + fkoPassword
		}
		return ""
	})
	code, out, errOut := r.irpExec(fkoArgs(r, t, f)...)
	if code != exitOK || !strings.Contains(out, "end=succeeded") || !strings.Contains(out, "falkordb: failed graph=praxium_main code=falkordb_query_failed") ||
		!strings.Contains(out, "  warning graph_copy_failed: ") || !strings.Contains(out, "Out of memory") {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	fkoNoPassword(t, out, errOut)
	r2 := irpNew(t)
	code, out, errOut = r2.irpExec(fkoArgs(r2, t, f, "-json")...)
	var got struct {
		Warnings []struct {
			Code  string
			Cause struct {
				Code  string
				Text  string
				Shown bool
			}
		}
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil || code != exitOK || len(got.Warnings) != 1 {
		t.Fatalf("code %d: %v\n%s\n%s", code, err, out, errOut)
	}
	if w := got.Warnings[0]; w.Code != "graph_copy_failed" || w.Cause.Code != "falkordb_query_failed" || !w.Cause.Shown || !strings.Contains(w.Cause.Text, "Out of memory") {
		t.Errorf("the warning: %+v", w)
	}
	fkoNoPassword(t, out, errOut)
}

// [REQ-1804]
// The words FalkorDB answered with go through the same taking out of the secrets as the cause of a run on the two commands that print them.
func TestWroTheCommandsOfFalkorDBTakeTheSecretsOutOfWhatItAnswered(t *testing.T) {
	r := irpNew(t)
	f := falkorsink.NewFake(t, "", fkoPassword)
	f.SetFault(func(args []string) string {
		if args[0] != "AUTH" && args[0] != "HELLO" {
			return "ERR denied for token=" + fkoPassword
		}
		return ""
	})
	pw := putFile(t, t.TempDir(), "falkordb.pw", []byte(fkoPassword+"\n"))
	code, out, errOut := r.irpExec("falkordb", "check", "-falkordb-addr", f.Addr(), "-falkordb-password-file", pw)
	if code == exitOK {
		t.Logf("the check passed against a fake that fails every command: %s", out)
	}
	fkoNoPassword(t, out, errOut)
	code, out, errOut = r.irpExec(fkoArgs(r, t, f)...)
	_ = code
	fkoNoPassword(t, out, errOut)
	code, out, errOut = r.irpExec("kg", "export", "falkordb", "-store-dsn-file", r.dsn, "-falkordb-addr", f.Addr(), "-falkordb-password-file", pw)
	if code == exitOK {
		t.Fatalf("an export that FalkorDB refuses succeeded:\n%s", out)
	}
	fkoNoPassword(t, out, errOut)
}

// [REQ-1805]
// A command that has a derived dataset to make and cannot write in its temporary directory stops before it opens anything, and says which directory and how to mend it;
// a source with no derived dataset does not need the directory and runs.
func TestWroTheCommandLineStopsBeforeItReadsWhenItCannotMakeTheSpoolsOfADerivedDataset(t *testing.T) {
	raw, err := os.ReadFile(sampleDir + "mapping.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["refinements"] = []any{map[string]any{"id": "r_servers", "input": "ds_servers", "ops": []any{map[string]any{"op": "dedupe", "columns": []string{"asset_id"}}}}}
	for _, f := range m["feeds"].([]any) {
		if fm := f.(map[string]any); fm["id"] == "f_server" {
			fm["dataset"] = "r_servers"
		}
	}
	text, _ := json.Marshal(m)
	derived := putFile(t, t.TempDir(), "derived.json", text)
	gone := filepath.Join(t.TempDir(), "gone", "tmp")

	r := irpNew(t)
	r.d.tmpDir = gone
	code, out, errOut := r.irpExec(r.irpArgs("-mapping", derived)...)
	if code == exitOK || out != "" {
		t.Fatalf("a run that cannot make its spools began: code %d\n%s", code, out)
	}
	irpHas(t, "the message", errOut, gone, "TMPDIR", "emptyDir", "join refinement")
	// nothing was opened: the database of the run has no run
	if code, out, errOut = r.irpExec(r.irpArgs()...); code != exitOK || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("a source with no derived dataset runs without the directory: code %d: %s\n%s", code, errOut, out)
	}
	r.d.tmpDir = t.TempDir()
	if code, out, errOut = r.irpExec(r.irpArgs("-mapping", derived)...); code != exitOK || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("a run with a directory it can write in: code %d: %s\n%s", code, errOut, out)
	}
}

// [REQ-1810] [REQ-1800]
// A server that copies a KG into FalkorDB and fails after a run that succeeded says so in every answer about the run: the run itself, the list of runs, with
// the same warning (its code, no dataset, and the cause with the words of why and no password), and a trial of the same source has the list of warnings
// and it is empty. The run ended as succeeded all the same.
func TestWroTheRunsOfAServerCarryTheWarningOfACopyThatFailed(t *testing.T) {
	f := falkorsink.NewFake(t, "", fkoPassword)
	f.SetFault(func(args []string) string {
		if args[0] == "GRAPH.QUERY" && strings.Contains(args[2], "MERGE") {
			return "ERR Out of memory with password=" + fkoPassword
		}
		return ""
	})
	pw := putFile(t, t.TempDir(), "falkordb.pw", []byte(fkoPassword+"\n"))
	s := trlUp(t, false, "viewer,editor,operator", "-falkordb-addr", f.Addr(), "-falkordb-password-file", pw)
	s.trlFirstRun(t)
	check := func(what string, warnings any) { t.Helper(); wroCheckCopyWarning(t, what, warnings) }
	one := s.wroWarned(t)
	if irwAt(one.doc, "data", "stage") != "succeeded" || irwAt(one.doc, "data", "end", "cause") != nil {
		t.Fatalf("the run: %s", one.text)
	}
	check("the run", irwAt(one.doc, "data", "warnings"))
	list := s.irwCall(t, http.MethodGet, "/v1/sync-runs", "", "")
	items, _ := irwAt(list.doc, "data").([]any)
	if len(items) != 1 {
		t.Fatalf("the list of runs: %s", list.text)
	}
	check("the list", items[0].(map[string]any)["warnings"])
	// a list of fields that names warnings gives them with no other field
	only := s.irwCall(t, http.MethodGet, "/v1/sync-runs?fields=id,warnings", "", "")
	if rows, _ := irwAt(only.doc, "data").([]any); len(rows) != 1 || rows[0].(map[string]any)["stage"] != nil || len(rows[0].(map[string]any)["warnings"].([]any)) != 1 {
		t.Errorf("the fields of the list: %s", only.text)
	}
	id, a := s.trlStart(t, "wro-key-trial-warnings", trlBody(trlMapping(), ""))
	if id == "" {
		t.Fatalf("a start: %d %s", a.status, a.text)
	}
	done := s.wroEnd(t, "/v1/trial-ingests/"+id)
	if w, ok := irwAt(done.doc, "data", "warnings").([]any); !ok || len(w) != 0 {
		t.Errorf("the warnings of a trial: %s", done.text)
	}
	s.irwNone(t, fkoPassword)
}

// wroCheckCopyWarning is the one warning of a copy into FalkorDB that ran out of memory, as a reader who may inspect the source reads it: with its words and
// without the password FalkorDB sent back.
func wroCheckCopyWarning(t *testing.T, what string, warnings any) {
	t.Helper()
	list, _ := warnings.([]any)
	if len(list) != 1 {
		t.Fatalf("%s: the warnings are %v", what, warnings)
	}
	w, _ := list[0].(map[string]any)
	cause, _ := w["cause"].(map[string]any)
	text, _ := cause["text"].(string)
	if w["code"] != "graph_copy_failed" || w["dataset"] != nil || cause["code"] != "falkordb_query_failed" || cause["shown"] != true || !strings.Contains(text, "Out of memory") {
		t.Errorf("%s: the warning is %v", what, w)
	}
	if strings.Contains(text, fkoPassword) {
		t.Errorf("%s: the password is in the cause", what)
	}
}

// wroWarned reads the first run until it tells its warning: the copy is made after the run is over, so the warning is there a moment later.
func (s *irwServer) wroWarned(t *testing.T) irwAnswer {
	t.Helper()
	var one irwAnswer
	for i := 0; i < 100; i++ {
		one = s.irwCall(t, http.MethodGet, "/v1/sync-runs/R-000001", "", "")
		if w, _ := irwAt(one.doc, "data", "warnings").([]any); len(w) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return one
}

// [REQ-1816] [REQ-1810] [REQ-1818] The warning of a copy that failed is kept with the run in the database: a server that is started again over the same store reads it in the run
// and in the list, with the cause taken out of the secrets, and it is there once; the KG says why its last copy failed from the state of the copy, kept in the database too.
func TestWroTheWarningOfACopyThatFailedIsStillThereWhenTheServerStartsAgain(t *testing.T) {
	f := falkorsink.NewFake(t, "", fkoPassword)
	f.SetFault(func(args []string) string {
		if args[0] == "GRAPH.QUERY" && strings.Contains(args[2], "MERGE") {
			return "ERR Out of memory with password=" + fkoPassword
		}
		return ""
	})
	pw := putFile(t, t.TempDir(), "falkordb.pw", []byte(fkoPassword+"\n"))
	first := trlUp(t, false, "viewer,editor,operator", "-falkordb-addr", f.Addr(), "-falkordb-password-file", pw)
	first.trlFirstRun(t)
	wroCheckCopyWarning(t, "the first server", irwAt(first.wroWarned(t).doc, "data", "warnings"))
	wroCheckExportCause(t, "the KG of the first server", first.irwCall(t, http.MethodGet, "/v1/kgs/main", "", ""))
	first.stop()
	// the same store and the same name: what is read now was kept by the first server
	again := irwServe(t, first.line...)
	one := again.irwCall(t, http.MethodGet, "/v1/sync-runs/R-000001", "", "")
	wroCheckCopyWarning(t, "the run after the restart", irwAt(one.doc, "data", "warnings"))
	list := again.irwCall(t, http.MethodGet, "/v1/sync-runs", "", "")
	items, _ := irwAt(list.doc, "data").([]any)
	if len(items) != 1 {
		t.Fatalf("the list of runs after the restart: %s", list.text)
	}
	wroCheckCopyWarning(t, "the list after the restart", items[0].(map[string]any)["warnings"])
	// the KG says why its last copy failed from the same record: the words are not lost with the memory of the server
	wroCheckExportCause(t, "the KG after the restart", again.irwCall(t, http.MethodGet, "/v1/kgs/main", "", ""))
	var kept string
	if err := first.db.QueryRow("SELECT counts -> 'outcome_warnings' ->> 0 FROM sync_run WHERE run_no = 1").Scan(&kept); err != nil || strings.Contains(kept, fkoPassword) || !strings.Contains(kept, "Out of memory") {
		t.Errorf("what the record keeps: %q %v", kept, err)
	}
	again.irwNone(t, fkoPassword)
}

// [REQ-1817]
// A trial of a source with a derived dataset, on a server whose temporary directory cannot be written in any more, fails as a setting of the server and not as a fault
// of the product: the class is config, the code says the directory, and the fixed words say what to give the server. A run ends the same way.
func TestWroATrialThatCannotWriteInTheTemporaryDirectoryFailsAsAConfigAndSaysHowToMendIt(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	s := trlUpWith(t, func(d *wiring) { d.tmpDir = tmp }, false, "viewer,editor,operator")
	s.trlFirstRun(t)
	// the directory was there when the server started (it refuses to start without it) and is gone now
	if err := os.RemoveAll(tmp); err != nil {
		t.Fatal(err)
	}
	derived := `{"kind":"mapping","name":"src_api","body":{"version":1,"id":"src_api","refinements":[{"id":"r_servers","input":"ds_servers","ops":[{"op":"dedupe","columns":["asset_id"]}]}],"feeds":[` +
		impFeed("f_src_api", "r_servers") + `]}}`
	id, a := s.trlStart(t, "wro-key-trial-tmpdir", trlBody(derived, ""))
	if id == "" {
		t.Fatalf("a start: %d %s", a.status, a.text)
	}
	done := s.wroEnd(t, "/v1/trial-ingests/"+id)
	if irwAt(done.doc, "data", "stage") != "failed" || irwAt(done.doc, "data", "end", "class") != "config" || irwAt(done.doc, "data", "end", "code") != "temp_dir_unwritable" {
		t.Fatalf("the end of the trial: %s", done.text)
	}
	reason, _ := irwAt(done.doc, "data", "end", "reason").(string)
	for _, word := range []string{"temporary directory", "TMPDIR", "emptyDir"} {
		if !strings.Contains(reason, word) {
			t.Errorf("the reason does not say %q: %s", word, reason)
		}
	}
	if text, _ := irwAt(done.doc, "data", "end", "cause", "text").(string); !strings.Contains(text, tmp) {
		t.Errorf("the cause does not name the directory: %q", text)
	}
}

// wroCheckExportCause is the answer about a KG whose last copy ran out of memory: the copy is not ok, the code says why, and the cause has the words of FalkorDB
// with the password taken out.
func wroCheckExportCause(t *testing.T, what string, a irwAnswer) {
	t.Helper()
	ex, _ := irwAt(a.doc, "data", "graph_export").(map[string]any)
	cause, _ := ex["cause"].(map[string]any)
	text, _ := cause["text"].(string)
	if ex["ok"] != false || ex["code"] != "falkordb_query_failed" || cause["shown"] != true || !strings.Contains(text, "Out of memory") || strings.Contains(a.text, fkoPassword) {
		t.Errorf("%s: the copy is %v", what, ex)
	}
}
