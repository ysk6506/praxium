package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// What the commands say comes next for a source that is no file (ADR-0171): it is read by a server, which is told the definitions and
// asked for a run with the REST route; praxium ingest run reads files only.

// [REQ-1175]
func TestIngestInitSaysHowToPutAnHttpSourceOnAServerAndStartItsRun(t *testing.T) {
	out := filepath.Join(t.TempDir(), "ex")
	d, _, stop := apiDeps(nil, nil)
	defer stop()
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"ingest", "init", "-out", out}, &stdout, &stderr, d); code != exitOK {
		t.Fatalf("%d %s", code, stderr.String())
	}
	for _, want := range []string{"4. To read an HTTP API", "praxium ingest import -data-dir", "-endpoint <address of the server>", "-source-ingestion",
		"POST", "/v1/sync-runs", `"first_apply"`} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("the next steps must say %q:\n%s", want, stdout.String())
		}
	}
}

// [REQ-1175]
func TestIngestImportOfAnHttpSourceSaysHowItsRunIsStartedAndOfAFileSourceThatRunReadsFiles(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	api := `{"version":1,"id":"src_api","adapter":"http","connection":{"base_url":"https://api.example.test/v1","auth":{"kind":"none"}},
	  "datasets":[{"id":"ds_a","request":{"path":"/servers"},"records_path":"items","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"serial_number"},{"name":"manufacturer"}]}]}`
	code, out, errOut := impImport(t, d, dir, api, impMapping("", impFeed("f_a", "ds_a")))
	if code != exitOK || !strings.Contains(out, "stored D-") {
		t.Fatalf("%d %s%s", code, out, errOut)
	}
	for _, want := range []string{"read by a server started with -source-ingestion", "-endpoint <address of the server>", "/v1/sync-runs", `"source_id":"src_api"`, `"accept":["first_apply"]`} {
		if !strings.Contains(out, want) {
			t.Errorf("the import must say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "ingest run still reads") {
		t.Errorf("an http source is not read by ingest run:\n%s", out)
	}
	d2 := modelWiring(t)
	dir2, _ := appliedFolder(t, d2)
	code, out, errOut = impImport(t, d2, dir2, impSource("src_files", "ds_a"), impMapping("", impFeed("f_a", "ds_a")))
	if code != exitOK || !strings.Contains(out, "ingest run still reads") || strings.Contains(out, "sync-runs") {
		t.Fatalf("a file source: %d %s%s", code, out, errOut)
	}
}
