package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// [REQ-709]
// Whatever is wrong in the folder when a run starts fails that run as config and changes nothing: organization properties
// that no longer fit the model, two sources of one name, a damaged definitions file, a damaged secrets file.
func TestSrkWhatIsWrongInTheFolderFailsTheRunAsConfig(t *testing.T) {
	const badOverlay = `{"schema_version":1,"kind":"type_overlay","target":{"kind":"object_type","id":"ot.no_such_type"},"properties":[{"name":"org.x","value_type":"string"}]}`
	cases := map[string]func(r *srkRig){
		"an overlay that does not fit": func(r *srkRig) { putOverlay(r.t, r.e.w, r.e.dataDir, "ot.no_such_type", badOverlay) },
		"two sources of one name": func(r *srkRig) {
			impPut(r.t, r.e.w, r.e.dataDir, definitions.Change{Kind: ingest.ItemKindSource, Name: "src_a", SchemaVersion: 1,
				Body: []byte(srkHTTPSource("src_a", "http://127.0.0.1:2/v1", ""))})
		},
		"a damaged definitions file": func(r *srkRig) { srkSpoil(r.t, filepath.Join(r.e.dataDir, definitionsfile.FileName)) },
		"a damaged secrets file":     func(r *srkRig) { srkSpoil(r.t, filepath.Join(r.e.dataDir, "secrets.json")) },
	}
	for _, name := range []string{"an overlay that does not fit", "two sources of one name", "a damaged definitions file", "a damaged secrets file"} {
		r := srkNewRig(t)
		r.srkDefine(srkHTTPSource("src_a", "http://127.0.0.1:1/v1", ""), "src_a")
		cases[name](r)
		if _, err := r.kit.beginRun(context.Background(), nil); setupClass(err) != ingest.EndConfig {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// srkSpoil writes a file that is not what it should be, for its owner only.
func srkSpoil(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// [REQ-709] [REQ-711]
// The small rules of the assembly: an error that says no class is the product's; a source with no connection names no
// secret; a name of the database answered with no address stops the run; the system's resolver answers a name; the read
// connection string names servers of the database too; a range that is not one is refused when the kit is made; and the
// record of runs is not opened on a database that cannot be reached.
func TestSrkTheSmallRulesOfTheAssembly(t *testing.T) {
	if setupClass(errors.New("x")) != ingest.EndProduct || usesSecret(ingest.Source{}) {
		t.Errorf("the class of a plain error, or a source without a connection")
	}
	r := srkNewRig(t)
	r.srkDefine(srkHTTPSource("src_a", "http://127.0.0.1:1/v1", ""), "src_a")
	r.kit.ownDB = []pgconn.Endpoint{{Host: "db.example.test", Port: 5432}}
	r.kit.resolve = func(context.Context, string) ([]netip.Addr, error) { return nil, nil }
	if _, err := r.kit.beginRun(context.Background(), nil); setupClass(err) != ingest.EndTransient {
		t.Errorf("a name with no address: %v", err)
	}
	if addrs, err := systemLookup(context.Background(), "localhost"); err != nil || len(addrs) == 0 {
		t.Errorf("the system's resolver: %v %v", addrs, err)
	}
	files := map[string]string{"/dsn": "host=192.0.2.20 dbname=praxium", "/read": "host=192.0.2.21 port=5433 dbname=praxium"}
	d := wiring{deps: fixedDeps()}
	d.env.ReadFile = func(p string) ([]byte, error) {
		if c, ok := files[p]; ok {
			return []byte(c), nil
		}
		return nil, os.ErrNotExist
	}
	var got *sourceKit
	d.sourcesReady = func(k *sourceKit) { got = k }
	o := serveOptions{store: storePostgres, storeDSNFile: "/dsn", storeReadDSNFile: "/read", storeDataDir: t.TempDir(), sources: sourceOptions{enabled: true, keyFile: "/k"}}
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 18081}
	if err := startSources(o, d, addr, logger(&bytes.Buffer{})); err != nil || got == nil || len(got.ownDB) != 2 || got.ownDB[1].Port != 5433 {
		t.Fatalf("the read connection string: %v %+v", err, got)
	}
	o.sources.denyRanges = "10.1.2.3/8"
	if err := startSources(o, d, addr, logger(&bytes.Buffer{})); err == nil || !strings.Contains(err.Error(), "-source-deny-ranges") {
		t.Errorf("a range that is not one: %v", err)
	}
	d.env.ReadFile = os.ReadFile
	_, _, err := openIngestStore(context.Background(), pgLink{dsnFile: dsnFile(t, "host="+filepath.Join(t.TempDir(), "nosocket")+" dbname=praxium")}, d, partRuns)
	if err == nil {
		t.Errorf("the record of runs opened on a database that is not there")
	}
}
