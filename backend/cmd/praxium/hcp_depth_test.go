package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// A source whose records are five links deep, read by a server and tried by a trial ingest (ADR-0251): the most steps there are, with a POST of the
// id a link ends with at the last one. The source, its links and its names are made up and nothing reaches past the loopback. Every helper starts
// with hcp.

// hcpAPI is the fake source: the systems, the storage of a system, a controller of it, its drives by links, and a POST that gives the drive of an id.
type hcpAPI struct {
	srv  *httptest.Server
	mu   sync.Mutex
	hits map[string]int
}

func hcpNewAPI(t *testing.T) *hcpAPI {
	t.Helper()
	a := &hcpAPI{hits: map[string]int{}}
	link := func(p string) string { return `{"@odata.id":"/v1` + p + `"}` }
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.hits[r.Method+" "+r.URL.Path]++
		a.mu.Unlock()
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		body := ""
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/Systems":
			body = `{"Members":[` + link("/Systems/S1") + `,` + link("/Systems/S2") + `]}`
		case r.Method == http.MethodGet && len(parts) == 3 && parts[1] == "Systems":
			body = `{"Storage":` + link("/Systems/"+parts[2]+"/Storage") + `}`
		case r.Method == http.MethodGet && len(parts) == 4 && parts[3] == "Storage":
			body = `{"Members":[` + link("/Systems/"+parts[2]+"/Storage/C1") + `]}`
		case r.Method == http.MethodGet && len(parts) == 5 && parts[3] == "Storage":
			body = `{"Drives":[` + link("/Systems/"+parts[2]+"/Drives/"+parts[2]+"-D1") + `,` + link("/Systems/"+parts[2]+"/Drives/"+parts[2]+"-D2") + `]}`
		case r.Method == http.MethodPost && r.URL.Path == "/v1/Drives:query":
			var in struct {
				Drive string `json:"drive"`
			}
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Drive == "" || strings.Contains(in.Drive, "/") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			body = `{"items":[{"Id":"` + in.Drive + `","Serial":"SN-` + in.Drive + `"}]}`
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *hcpAPI) hcpHits(key string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hits[key]
}

// hcpSource is the source of five steps: the drives of the controllers of the storage of the systems.
func hcpSource(base string) string {
	read := `{"id":"rd_drive","post_reads":true,"steps":[` +
		`{"id":"systems","request":{"path":"/Systems"},"items":"Members"},` +
		`{"id":"system","from":{"values":{"href":"[\"@odata.id\"]"}},"request":{"follow":"{from.href}"}},` +
		`{"id":"storage","from":{"values":{"href":"Storage[\"@odata.id\"]"}},"request":{"follow":"{from.href}"},"items":"Members"},` +
		`{"id":"controller","from":{"values":{"href":"[\"@odata.id\"]"}},"request":{"follow":"{from.href}"}},` +
		`{"id":"drive","from":{"values":{"drive":"Drives[*][\"@odata.id\"]"},"transform":{"drive":["last_segment"]}},"request":{"method":"POST","path":"/Drives:query","body":{"drive":"{from.drive}"}},"items":"items"}]}`
	return fmt.Sprintf(`{"version":1,"id":"src_api","adapter":"http","connection":{"base_url":%q,"follow_scope":"origin","requests_per_second":200,"auth":{"kind":"none"}},"reads":[%s],
	  "datasets":[{"id":"ds_servers","read":"rd_drive","step":"drive","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id","paths":["Id"]},{"name":"serial_number","paths":["Serial"]},{"name":"manufacturer","value":"Acme"}]}]}`, base, read)
}

// hcpUp starts a server on the PostgreSQL store with the source of five steps defined, and gives it the way trial_pg_test.go does.
func hcpUp(t *testing.T, api *hcpAPI) *trlServer {
	t.Helper()
	r := srkNewRig(t)
	host := "127.0.0.1:" + strconv.Itoa(api.srv.Listener.Addr().(*net.TCPAddr).Port)
	r.srkDefine(hcpSource("http://"+host+"/v1"), "src_api")
	r.srkPutToken("sec_api", "src_api", host, srkTok1)
	dsn := pgstore.NewTestDatabase(t)
	line := []string{"-store", "postgres", "-store-dsn-file", dsnFile(t, dsn), "-store-data-dir", r.e.dataDir, "-source-ingestion",
		"-secrets-key-file", r.keyFile, "-instance-name", "hcp-owner-0", "-dev-roles", "viewer,editor,operator"}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &trlServer{irwServer: irwServe(t, line...), db: db, dsn: dsn, base: "http://" + host + "/v1"}
}

// [REQ-1823]
// A source five steps deep is read by a server: the first run makes the KG with a drive of each of the four links, the POST of every request has the id
// the link ends with and never the link, and a trial of the same source reads the same drives, finds nothing to change, and leaves the KG as it was.
func TestHcpASourceFiveLinksDeepIsReadByARunAndTriedByATrial(t *testing.T) {
	api := hcpNewAPI(t)
	s := hcpUp(t, api)
	a := s.irwCall(t, http.MethodPost, "/v1/sync-runs", "hcp-key-run-0", `{"kg":"main","source_id":"src_api","accept":["first_apply"]}`)
	if run := hcpAwait(t, s, "/v1/sync-runs/"+irwRunID(t, a)); irwAt(run.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the first run: %s", run.text)
	}
	for key, want := range map[string]int{"GET /v1/Systems": 1, "GET /v1/Systems/S1": 1, "GET /v1/Systems/S2/Storage": 1, "GET /v1/Systems/S1/Storage/C1": 1, "POST /v1/Drives:query": 4} {
		if got := api.hcpHits(key); got != want {
			t.Errorf("%s: %d requests after the run, want %d", key, got, want)
		}
	}
	before := s.trlFingerprint(t)
	id, a := s.trlStart(t, "hcp-key-0001", trlBody(trlMapping(), ""))
	if id == "" {
		t.Fatalf("a start: %d %s", a.status, a.text)
	}
	done := hcpAwait(t, s, "/v1/trial-ingests/"+id)
	data := irAtMap(done.doc, "data")
	if data["stage"] != "succeeded" || irwAt(data, "end", "code") != nil {
		t.Fatalf("the trial: %s", done.text)
	}
	ds, _ := irwAt(data, "report", "datasets").([]any)
	if len(ds) != 1 || irwAt(ds[0], "records") != 4.0 || irwAt(ds[0], "coverage") != "complete" {
		t.Errorf("the report of the trial: %s", done.text)
	}
	if got := api.hcpHits("POST /v1/Drives:query"); got != 8 {
		t.Errorf("%d POSTs after the run and the trial, want 8", got)
	}
	if after := s.trlFingerprint(t); after != before {
		t.Error("the trial changed the KG or the tables of the runs")
	}
}

// hcpAwait waits until the run or the trial at path is over. A source of five links takes a few seconds, so it asks once a second: the calls of an
// account are limited (ADR-0184), and the clock of the test server stands still, so the limit does not fill up again within a test.
func hcpAwait(t *testing.T, s *trlServer, path string) irwAnswer {
	t.Helper()
	var a irwAnswer
	for i := 0; i < 40; i++ {
		a = s.irwCall(t, http.MethodGet, path, "", "")
		stage, _ := irwAt(a.doc, "data", "stage").(string)
		if a.status == http.StatusOK && (stage == "succeeded" || stage == "failed" || stage == "canceled") {
			return a
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("%s is not over: %s", path, a.text)
	return a
}
