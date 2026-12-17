package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The values of the steps before that a request did not take, told by every reader of a run (ADR-0251, ADR-0250). The source, its links and its names are made
// up (hcpAPI): the last step takes the link of a drive and sends it as it is, which a body that is the id of a drive does not take. Every helper starts with hns.

// hnsSource is the source of five steps whose last step has no transform, so that it has the link of each drive to send.
func hnsSource(base string) string { return hcpSourceOf(base, "") }

// hnsWarning is the one warning of the dataset ds_servers that the answer has, as a reader who may inspect the source reads it, and its words.
func hnsWarning(t *testing.T, what string, warnings any) string {
	t.Helper()
	list, _ := warnings.([]any)
	if len(list) != 1 {
		t.Fatalf("%s: the warnings are %v", what, warnings)
	}
	w, _ := list[0].(map[string]any)
	cause, _ := w["cause"].(map[string]any)
	text, _ := cause["text"].(string)
	if w["code"] != "values_not_sent" || w["dataset"] != "ds_servers" || cause["code"] != "values_not_sent" || cause["shown"] != true ||
		!strings.Contains(text, "4 values were not sent in a request") || !strings.Contains(text, "last_segment") {
		t.Errorf("%s: the warning is %v", what, w)
	}
	return text
}

// [REQ-1830] [REQ-1810]
// A server that reads a source whose last step has links it cannot send tells it in the warnings of the run (in the run and in the list) and of a trial of the
// same source, with how many values and why, and the run and the trial say that the dataset was not read whole. No answer holds a link.
func TestHnsAServerTellsTheValuesItDidNotSendAsAWarningOfTheRunAndOfTheTrial(t *testing.T) {
	api := hcpNewAPI(t)
	s := hcpUpWith(t, api, hnsSource)
	a := s.irwCall(t, http.MethodPost, "/v1/sync-runs", "hns-key-run-0", `{"kg":"main","source_id":"src_api","accept":["first_apply","incomplete"]}`)
	run := s.wroEnd(t, "/v1/sync-runs/"+irwRunID(t, a))
	if irwAt(run.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the run: %s", run.text)
	}
	text := hnsWarning(t, "the run", irwAt(run.doc, "data", "warnings"))
	list := s.irwCall(t, http.MethodGet, "/v1/sync-runs", "", "")
	items, _ := irwAt(list.doc, "data").([]any)
	if len(items) != 1 {
		t.Fatalf("the list of runs: %s", list.text)
	}
	if got := hnsWarning(t, "the list", items[0].(map[string]any)["warnings"]); got != text {
		t.Errorf("the list says %q and the run %q", got, text)
	}
	datasets, _ := irwAt(run.doc, "data", "report", "datasets").([]any)
	if len(datasets) != 1 || irwAt(datasets[0], "coverage") != "incomplete" {
		t.Fatalf("the report of the run: %s", run.text)
	}
	if ns, _ := irwAt(datasets[0], "not_sent").([]any); len(ns) != 1 || ns[0].(map[string]any)["count"] != 4.0 {
		t.Errorf("the not_sent of the dataset: %v", datasets[0])
	}
	id, started := s.trlStart(t, "hns-key-trial", trlBody(trlMapping(), ""))
	if id == "" {
		t.Fatalf("a start: %d %s", started.status, started.text)
	}
	done := s.wroEnd(t, "/v1/trial-ingests/"+id)
	if got := hnsWarning(t, "the trial", irwAt(done.doc, "data", "warnings")); got != text {
		t.Errorf("the trial says %q and the run %q", got, text)
	}
	s.irwNone(t, "Drives/S1-D1", "Drives/S2-D2", "@odata.id")
}

// [REQ-1830] [REQ-1803]
// The command line says it too, in its text and in -json, from the same warning: the dataset, how many values and why, and no link.
func TestHnsTheCommandLineTellsTheValuesItDidNotSendInTextAndInJSON(t *testing.T) {
	srv := hcpNewAPI(t).srv
	r := irpNew(t)
	dir := t.TempDir()
	src := putFile(t, dir, "source.json", []byte(hnsSource(srv.URL+"/v1")))
	mp := putFile(t, dir, "mapping.json", []byte(`{"feeds":[{"id":"f_rack","dataset":"ds_servers","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
 "attributes":[{"attribute":"name","column":"serial_number"},{"attribute":"asset_tag","column":"asset_id"}],
 "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"asset_id"}],"priority":1}]}]}`))
	args := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", src, "-mapping", mp, "-accept", "first_apply,incomplete"}
	code, out, errOut := r.irpExec(args...)
	irpHas(t, "the output", out, "warning values_not_sent: 4 values were not sent in a request", "last_segment")
	if strings.Contains(out+errOut, "Drives/S1-D1") {
		t.Errorf("a link is in the output:\n%s\n%s", out, errOut)
	}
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
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out2)), &got); err != nil {
		t.Fatalf("code %d %d: %v\n%s\n%s", code, code2, err, out2, errOut2)
	}
	if len(got.Warnings) != 1 || got.Warnings[0].Code != "values_not_sent" || got.Warnings[0].Dataset == nil || *got.Warnings[0].Dataset != "ds_servers" ||
		!got.Warnings[0].Cause.Shown || !strings.Contains(got.Warnings[0].Cause.Text, "4 values were not sent in a request") || !strings.Contains(got.Warnings[0].Cause.Text, "last_segment") {
		t.Errorf("the warnings in -json: %+v", got.Warnings)
	}
	if strings.Contains(out2+errOut2, "Drives/S1-D1") {
		t.Errorf("a link is in -json:\n%s", out2)
	}
}
