package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// crdSecret is the value the tests give as a token; no output of a command may hold it.
const crdSecret = "crd-token-value-9f3a"

// crdSource serves two racks to a caller that sends the token and answers 401 to any other, and gives the definitions that read it.
func crdSource(t *testing.T) (srcFile, mapFile string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+crdSecret {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"items":[{"id":"RK-1","name":"rack-1"},{"id":"RK-2","name":"rack-2"}]}`)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	src := `{"id":"src_crd","adapter":"http","connection":{"base_url":"` + srv.URL + `","auth":{"kind":"bearer","credential":{"secret_id":"sec_crd"}}},
 "datasets":[{"id":"ds_racks","request":{"path":"/racks"},"records_path":"items","natural_key":["id"],"columns":[{"name":"id"},{"name":"name"}]}]}`
	mp := `{"feeds":[{"id":"f_rack","dataset":"ds_racks","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
 "attributes":[{"attribute":"name","column":"name"},{"attribute":"asset_tag","column":"id"}],
 "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"id"}],"priority":1}]}]}`
	return putFile(t, dir, "source.json", []byte(src)), putFile(t, dir, "mapping.json", []byte(mp))
}

// [REQ-441] A run of an http source from the command line has no secret store: the token comes from a file given as -credential <secret id>.<field>=<file>,
// is used for that run only, and is in no output.
func TestCrdAnHTTPSourceRunsWithTheTokenOfAFileAndNoOutputHoldsIt(t *testing.T) {
	r := irpNew(t)
	src, mp := crdSource(t)
	tok := putFile(t, t.TempDir(), "token", []byte(crdSecret+"\n"))
	code, out, errOut := r.irpExec("ingest", "run", "-store-dsn-file", r.dsn, "-source", src, "-mapping", mp, "-credential", "sec_crd.token="+tok)
	if code != exitOK || !strings.Contains(out, "end=succeeded") || !strings.Contains(out, "dataset ds_racks coverage=complete pages=1 records=2 ") {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	if strings.Contains(out+errOut, crdSecret) {
		t.Fatalf("the value of the secret is in the output:\n%s\n%s", out, errOut)
	}
}

// [REQ-441] A secret the source names and no -credential gives, a -credential for a secret it does not name, a value given in place of a file and an
// -input for a source that is not a file source are all refused before anything is read, and no message repeats what was typed.
func TestCrdACredentialThatDoesNotFitTheSourceIsRefusedWithoutRepeatingIt(t *testing.T) {
	r := irpNew(t)
	src, mp := crdSource(t)
	tok := putFile(t, t.TempDir(), "token", []byte(crdSecret))
	base := []string{"ingest", "run", "-store-dsn-file", r.dsn, "-source", src, "-mapping", mp}
	for name, extra := range map[string][]string{
		"none given":     nil,
		"another secret": {"-credential", "sec_other.token=" + tok},
		"a value":        {"-credential", "sec_crd.token=" + crdSecret},
		"no field":       {"-credential", "sec_crd=" + tok},
		"an unknown one": {"-credential", "sec_crd.apikey=" + tok},
		"an input":       {"-credential", "sec_crd.token=" + tok, "-input", "ds_racks=" + tok},
	} {
		code, out, errOut := r.irpExec(append(append([]string{}, base...), extra...)...)
		if code == exitOK || out != "" && strings.Contains(out, "end=succeeded") {
			t.Errorf("%s: code %d was not refused: %s", name, code, out)
		}
		if strings.Contains(out+errOut, crdSecret) {
			t.Errorf("%s: the value is repeated: %s", name, errOut)
		}
	}
	if code, _, errOut := r.irpExec(base...); code == exitOK || !strings.Contains(errOut, "sec_crd") {
		t.Errorf("a secret the source names is asked for by its id: %d %s", code, errOut)
	}
}
