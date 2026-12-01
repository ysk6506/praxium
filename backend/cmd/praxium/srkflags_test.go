package main

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// [REQ-708] [REQ-709] [REQ-444]
// The flags of the reading of sources are checked before anything is opened: its flags without -source-ingestion, the
// flag without the PostgreSQL store, the data folder or the key file, and a range that is not one are refused, and the
// server does not listen. The data folder belongs to the file store and the PostgreSQL store, not to the memory store, and
// a PostgreSQL server does not make one that is not there.
func TestSrkTheFlagsOfTheReadingOfSourcesAreChecked(t *testing.T) {
	dir := t.TempDir()
	pg := []string{"-store", "postgres", "-store-dsn-file", "/dsn", "-store-data-dir", dir}
	on := append([]string{"-source-ingestion", "-secrets-key-file", "/keys/master.key"}, pg...)
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"a key file without the reading", []string{"-secrets-key-file", "/k"}, "-secrets-key-file belongs to -source-ingestion"},
		{"plaintext ranges without the reading", []string{"-source-plaintext-ranges", "10.0.0.0/8"}, "-source-plaintext-ranges belongs to -source-ingestion"},
		{"deny ranges without the reading", append([]string{"-source-deny-ranges", "10.0.0.0/8"}, pg...), "-source-deny-ranges belongs to -source-ingestion"},
		{"the reading on the memory store", []string{"-source-ingestion", "-secrets-key-file", "/k"}, "needs -store postgres"},
		{"the reading on the file store", []string{"-source-ingestion", "-secrets-key-file", "/k", "-store", "file", "-store-data-dir", dir}, "needs -store postgres"},
		{"the reading without a folder", []string{"-source-ingestion", "-secrets-key-file", "/k", "-store", "postgres", "-store-dsn-file", "/dsn"}, "needs -store-data-dir"},
		{"the reading without a key file", append([]string{"-source-ingestion"}, pg...), "needs -secrets-key-file"},
		{"a plaintext range with host bits", append(on, "-source-plaintext-ranges", "10.1.2.3/8"), "-source-plaintext-ranges"},
		{"a deny range that is a name", append(on, "-source-deny-ranges", "db.example.test"), "-source-deny-ranges"},
		{"a folder with the memory store", []string{"-store", "memory", "-store-data-dir", dir}, "-store file"},
		{"a folder of postgres that is not there", []string{"-store", "postgres", "-store-dsn-file", "/dsn", "-store-data-dir", filepath.Join(dir, "none")}, "does not make it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, listeners, stop := apiDeps(map[string]string{"/dev-token": fakeToken, "/dsn": "host=/nowhere dbname=x"}, nil)
			defer stop()
			called := false
			d.sourcesReady = func(*sourceKit) { called = true }
			var stderr bytes.Buffer
			code := execute(append([]string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token"}, c.args...), &bytes.Buffer{}, &stderr, d)
			if code != exitFailure || !strings.Contains(stderr.String(), c.want) || called {
				t.Fatalf("code %d, stderr %q, want it to mention %q", code, stderr.String(), c.want)
			}
			select {
			case <-listeners:
				t.Fatal("the server listened")
			default:
			}
		})
	}
	if _, err := os.Stat(filepath.Join(dir, "none")); err == nil {
		t.Errorf("the server made the data folder")
	}
	if code, out, _ := helpRun(t, "api", "serve", "-h"); code != exitFailure || !strings.Contains(out, "-source-ingestion") || !strings.Contains(out, "-source-plaintext-ranges") ||
		!strings.Contains(out, "-store postgres: the data folder of the definitions and secrets") {
		t.Errorf("the help of api serve: %s", out)
	}
}

// [REQ-709]
// Without -source-ingestion nothing of the reading is put together, whatever else is given: not even the connection
// string is read for the server's own database. With it, the kit has the address the server listens on, the operator's
// ranges, the key file and the servers of the database.
func TestSrkWithoutTheFlagNothingIsPutTogether(t *testing.T) {
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 18080}
	var got *sourceKit
	d := wiring{deps: fixedDeps(), sourcesReady: func(k *sourceKit) { got = k }}
	d.env.ReadFile = func(string) ([]byte, error) { t.Fatal("a file was read"); return nil, nil }
	off := serveOptions{store: storePostgres, storeDSNFile: "/dsn", storeDataDir: t.TempDir(), sources: sourceOptions{keyFile: "/k"}}
	if err := startSources(off, d, addr, logger(&bytes.Buffer{})); err != nil || got != nil {
		t.Fatalf("off: %v %v", err, got)
	}
	d.env.ReadFile = func(string) ([]byte, error) { return []byte("host=192.0.2.20 port=5433 dbname=praxium\n"), nil }
	on := off
	on.sources = sourceOptions{enabled: true, keyFile: "/k", plaintextRanges: "192.0.2.0/24", denyRanges: "10.9.0.0/16"}
	var log bytes.Buffer
	if err := startSources(on, d, addr, logger(&log)); err != nil || got == nil {
		t.Fatalf("on: %v", err)
	}
	if got.self.String() != "127.0.0.1:18080" || len(got.plain) != 1 || len(got.deny) != 1 || got.loc.keyFile != "/k" || got.loc.dataDir != on.storeDataDir ||
		len(got.ownDB) != 1 || got.ownDB[0].Port != 5433 || !strings.Contains(log.String(), "reads the sources") {
		t.Errorf("the kit: %+v\n%s", got, log.String())
	}
	if err := startSources(on, d, &net.UnixAddr{Name: "/s", Net: "unix"}, logger(&log)); err == nil {
		t.Errorf("an address that is not one of IP is taken")
	}
	d.env.ReadFile = func(string) ([]byte, error) { return nil, os.ErrNotExist }
	if err := startSources(on, d, addr, logger(&log)); err == nil {
		t.Errorf("a connection string that cannot be read is taken")
	}
}

// [REQ-709]
// A secret store opened for a run takes no lock (a command that writes holds the folder at the same time), needs the key and
// never makes it, writes nothing, and does not make a data folder that is not there.
func TestSrkASecretStoreOfARunHoldsNoLockNeedsTheKeyAndWritesNothing(t *testing.T) {
	e := newSecEnv(t)
	e.secPut("db_main")
	held, err := openSecretStore(e.w, secretLocation{dataDir: e.dataDir}, secretChange)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	st, err := openSecretStore(e.w, secretLocation{dataDir: e.dataDir}, secretServe)
	if err != nil {
		t.Fatalf("the store of a run cannot be opened while a command holds the folder: %v", err)
	}
	if st.unlock != nil || st.keys == nil || st.keys.mayCreate != nil {
		t.Errorf("the store of a run holds a lock or may make a key")
	}
	use := secrets.Use{SourceID: "src_db", Host: "db.example.test", Port: 5432, Purpose: secrets.PurposeRun}
	opened, err := st.svc.Opener().Open(context.Background(), "db_main", use)
	if err != nil {
		t.Fatal(err)
	}
	opened.Close()
	if _, err := st.svc.Writer().AddVersion(context.Background(), "db_main", secrets.NewFields(map[string]string{"username": "u", "password": "p"})); err == nil {
		t.Errorf("the store of a run wrote a secret")
	}
	keys := e.secKeyFiles()
	if len(keys) != 1 {
		t.Fatalf("key files: %v", keys)
	}
	if err := os.Remove(keys[0]); err != nil {
		t.Fatal(err)
	}
	st, err = openSecretStore(e.w, secretLocation{dataDir: e.dataDir}, secretServe)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.svc.Opener().Open(context.Background(), "db_main", use); kernel.CodeOf(err) != secrets.CodeMasterKeyMissing {
		t.Errorf("no key: %v", err)
	}
	if len(e.secKeyFiles()) != 0 {
		t.Errorf("a key was made")
	}
	if _, err := openSecretStore(e.w, secretLocation{dataDir: filepath.Join(e.dataDir, "no")}, secretServe); err == nil {
		t.Errorf("a folder that is not there is opened")
	}
	if _, err := os.Stat(filepath.Join(e.dataDir, "no")); err == nil {
		t.Errorf("the folder was made")
	}
}

// [REQ-710]
// The only way of the program to the decryption of a secret of a source is the reading of sources: the opening port is
// asked for in sourcerun.go alone, the opening for a run is named in the assembly and there alone, and no file opens a
// secret through the service directly.
func TestSrkOnlyTheReadingOfSourcesReachesTheDecryption(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources: %v", err)
	}
	fset := token.NewFileSet()
	seen := map[string]int{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if x.Sel.Name == "Opener" {
					seen["Opener@"+name]++
				}
				if inner, ok := x.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "svc" && x.Sel.Name == "Open" {
					seen["svc.Open@"+name]++
				}
			case *ast.Ident:
				if x.Name == "secretServe" {
					seen["secretServe@"+name]++
				}
			}
			return true
		})
	}
	for key := range seen {
		where := key[strings.Index(key, "@")+1:]
		ok := (strings.HasPrefix(key, "Opener@") && where == "sourcerun.go") ||
			(strings.HasPrefix(key, "secretServe@") && (where == "sourcerun.go" || where == "secretassembly.go"))
		if !ok {
			t.Errorf("%s reaches the decryption of a secret", key)
		}
	}
	if seen["Opener@sourcerun.go"] == 0 || seen["secretServe@sourcerun.go"] == 0 {
		t.Errorf("the reading of sources was not found: %v", seen)
	}
}
