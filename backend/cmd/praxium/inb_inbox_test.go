package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/filesource"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-447] [REQ-444] The input folder is outside the data folder and the folder of the key, and neither holds it, whichever way a link goes.
func TestInbInputFolderIsApartFromTheDataFolderAndTheKeyFolder(t *testing.T) {
	root := t.TempDir()
	mk := func(parts ...string) string {
		p := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(p, 0o750); err != nil {
			t.Fatal(err)
		}
		return p
	}
	data, keys, inbox := mk("data"), mk("keys"), mk("inbox")
	key := filepath.Join(keys, "master.key")
	if err := checkInbox(inbox, data, key); err != nil {
		t.Fatalf("a folder of its own: %v", err)
	}
	if err := checkInbox("", data, key); err != nil {
		t.Fatalf("no input folder is no error: %v", err)
	}
	if err := os.Symlink(data, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][3]string{
		"the data folder":         {data, data, key},
		"under the data folder":   {mk("data", "in"), data, key},
		"over the data folder":    {root, data, key},
		"a link to the data":      {filepath.Join(root, "alias"), data, key},
		"the key folder":          {keys, data, key},
		"not there":               {filepath.Join(root, "nothing"), data, key},
		"a file and not a folder": {key, data, key},
		"under the key folder":    {mk("keys", "in"), data, key},
	} {
		if name == "a file and not a folder" {
			_ = os.WriteFile(key, []byte("x"), 0o600)
		}
		if err := checkInbox(c[0], c[1], c[2]); err == nil {
			t.Errorf("%s: the input folder was taken", name)
		}
	}
}

// [REQ-486] The assembly opens a reader for every kind of adapter ingestsvc tells of, and for no other: a kind is added in both places or the test fails.
func TestInbEveryAdapterTheServiceTellsOfHasAnOpenerAndTheOtherWayRound(t *testing.T) {
	for _, a := range ingestsvc.Adapters() {
		if _, ok := readerOpeners[a.ID]; !ok {
			t.Errorf("the adapter %s has no opener in the assembly", a.ID)
		}
	}
	if len(readerOpeners) != len(ingestsvc.Adapters()) {
		t.Errorf("%d openers for %d adapters", len(readerOpeners), len(ingestsvc.Adapters()))
	}
}

// [REQ-447] A file source of the definitions is read from the input folder by the names it gives, and a server with no input folder says what to do.
func TestInbAFileSourceReadsTheNamesOfItsDefinitionFromTheInputFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "racks.csv"), []byte("id,name\nRK-1,a\nRK-2,b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src, err := ingest.ParseAdapterSource(strings.NewReader(`{"id":"src_files","adapter":"file","connection":{"files":{"ds_racks":"racks.csv"}},
 "datasets":[{"id":"ds_racks","parser":"csv","natural_key":["id"],"columns":[{"name":"id"},{"name":"name"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	in, err := filesource.OpenInbox(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	rd, err := readerOpeners[ingest.AdapterFile](src, readerDeps{inbox: in})
	if err != nil {
		t.Fatal(err)
	}
	if res := rd.Check(context.Background(), src.ID, src.Datasets[0]); res.Kind != ingest.CheckOK || res.Rows != 2 {
		t.Fatalf("%+v", res)
	}
	_, err = readerOpeners[ingest.AdapterFile](src, readerDeps{})
	if kernel.CodeOf(err) != codeSourceNotOnServer || !strings.Contains(err.Error(), "-source-inbox") {
		t.Fatalf("%v", err)
	}
}

// [REQ-442] The value of a secret is taken out of the secret service in one file of the assembly: the one that reads the sources (sourcerun.go). The commands
// that keep the secrets (secret*.go) write them and never open one for a use.
func TestInbOnlyTheReadingOfSourcesOpensASecretForAUse(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "sourcerun.go" {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), ".Opener()") {
			t.Errorf("%s opens a secret for a use; only sourcerun.go does", f)
		}
	}
}
