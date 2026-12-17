package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// [REQ-1825]
// The curl commands that `ingest init` and `ingest import` print for starting the first run of a source carry an Idempotency-Key, which the start
// of a run needs: a person who types them as they are gets a run and not a refusal.
func TestHcpTheCurlCommandsThatTheCommandLinePrintsForTheFirstRunCarryAnIdempotencyKey(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	api := `{"version":1,"id":"src_api","adapter":"http","connection":{"base_url":"https://api.example.test/v1","auth":{"kind":"none"}},
	  "datasets":[{"id":"ds_a","request":{"path":"/servers"},"records_path":"items","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"serial_number"},{"name":"manufacturer"}]}]}`
	code, imported, errOut := impImport(t, d, dir, api, impMapping("", impFeed("f_a", "ds_a")))
	if code != exitOK {
		t.Fatalf("%d %s%s", code, imported, errOut)
	}
	d2, _, stop := apiDeps(nil, nil)
	defer stop()
	var initialized, initErr bytes.Buffer
	if code := execute([]string{"ingest", "init", "-out", filepath.Join(t.TempDir(), "ex")}, &initialized, &initErr, d2); code != exitOK {
		t.Fatalf("%d %s", code, initErr.String())
	}
	for name, out := range map[string]string{"ingest import": imported, "ingest init": initialized.String()} {
		start := strings.Index(out, "POST \"$BASE/v1/sync-runs\"")
		if start < 0 {
			t.Fatalf("%s prints no start of a run:\n%s", name, out)
		}
		command := out[start:]
		if end := strings.Index(command, "'\n"); end >= 0 {
			command = command[:end]
		}
		if !strings.Contains(command, `-H "Idempotency-Key: `) {
			t.Errorf("%s: the curl command that starts a run has no Idempotency-Key:\n%s", name, command)
		}
	}
	if !strings.Contains(imported, `Idempotency-Key: src_api-first-run-0001`) {
		t.Errorf("the key of an import names the source:\n%s", imported)
	}
}
