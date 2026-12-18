package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The rate that the source asked a read to reduce, told by every reader of a run (ADR-0261, ADR-0239, ADR-0250). The source, its host and its rows are made up: a
// fake API on the loopback that answers 429 with Retry-After to the first request of every read and then gives its one server. Every helper starts with rrv.

// rrvAPI is that fake API: the requests with an odd number (the first, the third) are answered 429 with Retry-After of one second, the others give one server.
func rrvAPI(t *testing.T) *hcpAPI {
	t.Helper()
	pgconn.TestInParallel(t)
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		limited := n%2 == 1
		mu.Unlock()
		if limited {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"items":[{"asset_id":"a1","serial_number":"SN-1","manufacturer":"Acme"}]}`)
	}))
	t.Cleanup(srv.Close)
	return &hcpAPI{srv: srv, hits: map[string]int{}}
}

// rrvSource is the source src_api that reads ds_servers from the fake API, with no sign-in.
func rrvSource(base string) string { return wroSource("src_api", base, "") }

// rrvWarning is the one warning of the dataset ds_servers that an answer has, as a reader who may inspect the source reads it, and its words.
func rrvWarning(t *testing.T, what string, warnings any) string {
	t.Helper()
	list, _ := warnings.([]any)
	if len(list) != 1 {
		t.Fatalf("%s: the warnings are %v", what, warnings)
	}
	w, _ := list[0].(map[string]any)
	cause, _ := w["cause"].(map[string]any)
	text, _ := cause["text"].(string)
	if w["code"] != "rate_reduced" || w["dataset"] != "ds_servers" || cause["code"] != "rate_reduced" || cause["shown"] != true ||
		!strings.Contains(text, "429") || !strings.Contains(text, "1 answer of 429 or 503") || !strings.Contains(text, "requests a second") {
		t.Errorf("%s: the warning is %v", what, w)
	}
	return text
}

// [REQ-1970] [REQ-1971] [REQ-1972]
// A server that reads a source whose API answers 429 with Retry-After finishes the run as succeeded and tells the slowed read in the run (the report of the
// dataset and its warning), in the list of runs, and in its log, with the status, how many answers and how long the read waited. The dataset is complete.
func TestRrvAServerTellsTheRateTheSourceReducedInTheRunTheListAndTheLog(t *testing.T) {
	s := hcpUpWith(t, rrvAPI(t), rrvSource)
	a := s.irwCall(t, http.MethodPost, "/v1/sync-runs", "rrv-key-run-0", `{"kg":"main","source_id":"src_api","accept":["first_apply"]}`)
	run := s.wroEnd(t, "/v1/sync-runs/"+irwRunID(t, a))
	if irwAt(run.doc, "data", "stage") != "succeeded" || irwAt(run.doc, "data", "end", "code") != nil {
		t.Fatalf("the run: %s", run.text)
	}
	text := rrvWarning(t, "the run", irwAt(run.doc, "data", "warnings"))
	datasets, _ := irwAt(run.doc, "data", "report", "datasets").([]any)
	if len(datasets) != 1 || irwAt(datasets[0], "coverage") != "complete" {
		t.Fatalf("the report of the run: %s", run.text)
	}
	rr, _ := irwAt(datasets[0], "rate_reduced").(map[string]any)
	if rr["status"] != 429.0 || rr["answers"] != 1.0 || rr["waited_seconds"] != 1.0 || rr["requests_per_second_from"] != 5.0 || rr["requests_per_second_to"] != 2.5 ||
		rr["concurrent_from"] != 1.0 || rr["concurrent_to"] != 1.0 {
		t.Errorf("the rate_reduced of the dataset: %v", rr)
	}
	list := s.irwCall(t, http.MethodGet, "/v1/sync-runs", "", "")
	items, _ := irwAt(list.doc, "data").([]any)
	if len(items) != 1 {
		t.Fatalf("the list of runs: %s", list.text)
	}
	if got := rrvWarning(t, "the list", items[0].(map[string]any)["warnings"]); got != text {
		t.Errorf("the list says %q and the run %q", got, text)
	}
	if log := s.errs(); !strings.Contains(log, "rate_reduced") || !strings.Contains(log, "src_api") || !strings.Contains(log, "ds_servers") || !strings.Contains(log, "429") {
		t.Errorf("the log of the server does not tell that the read was slowed:\n%s", log)
	}
}

// [REQ-1970] [REQ-1971]
// The command line tells it too, in its text and in -json, from the same warning and the same line of the report.
func TestRrvTheCommandLineTellsTheRateTheSourceReducedInTextAndInJSON(t *testing.T) {
	srv := rrvAPI(t).srv
	r := irpNew(t)
	dir := t.TempDir()
	src := putFile(t, dir, "source.json", []byte(rrvSource(srv.URL+"/v1")))
	mp := putFile(t, dir, "mapping.json", []byte(`{"feeds":[{"id":"f_rack","dataset":"ds_servers","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
 "attributes":[{"attribute":"name","column":"serial_number"},{"attribute":"asset_tag","column":"asset_id"}],
 "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"asset_id"}],"priority":1}]}]}`))
	args := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", src, "-mapping", mp, "-accept", "first_apply"}
	code, out, errOut := r.irpExec(args...)
	if code != exitOK {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	irpHas(t, "the output", out, "warning rate_reduced: ", "429", "requests a second")
	code2, out2, errOut2 := r.irpExec(append(args, "-json")...)
	var got struct {
		Warnings []struct {
			Code    string  `json:"code"`
			Dataset *string `json:"dataset"`
			Cause   struct {
				Code  string `json:"code"`
				Text  string `json:"text"`
				Shown bool   `json:"shown"`
			} `json:"cause"`
		} `json:"warnings"`
		Report struct {
			Datasets []struct {
				Dataset     string `json:"dataset"`
				RateReduced *struct {
					Status  int `json:"status"`
					Answers int `json:"answers"`
				} `json:"rate_reduced"`
			} `json:"datasets"`
		} `json:"report"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out2)), &got); err != nil {
		t.Fatalf("code %d %d: %v\n%s\n%s", code, code2, err, out2, errOut2)
	}
	if len(got.Warnings) != 1 || got.Warnings[0].Code != "rate_reduced" || got.Warnings[0].Dataset == nil || *got.Warnings[0].Dataset != "ds_servers" ||
		!got.Warnings[0].Cause.Shown || !strings.Contains(got.Warnings[0].Cause.Text, "429") {
		t.Errorf("the warnings in -json: %+v", got.Warnings)
	}
	if len(got.Report.Datasets) != 1 || got.Report.Datasets[0].RateReduced == nil || got.Report.Datasets[0].RateReduced.Status != 429 || got.Report.Datasets[0].RateReduced.Answers != 1 {
		t.Errorf("the report in -json: %+v", got.Report.Datasets)
	}
}
