package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// srkServe starts a development server on the PostgreSQL store of dsn with the arguments given, and returns its client
// commands and the kit of its sources. The server is stopped when the test ends.
func srkServe(t *testing.T, dsn string, extra ...string) (client func(args ...string) (int, string, string), kit *sourceKit, addr net.Addr) {
	t.Helper()
	d, listeners, cancel := apiDeps(map[string]string{"/dev-token": fakeToken}, nil)
	files := d.env.ReadFile
	d.env.ReadFile = func(path string) ([]byte, error) {
		if data, err := files(path); err == nil {
			return data, nil
		}
		return os.ReadFile(path)
	}
	d.open = systemOpen
	kits := make(chan *sourceKit, 1)
	d.sourcesReady = func(k *sourceKit) { kits <- k }
	errFile, errText := logFile(t)
	done := make(chan int, 1)
	args := append([]string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token",
		"-store", "postgres", "-store-dsn-file", dsnFile(t, dsn)}, extra...)
	go func() { done <- execute(args, &bytes.Buffer{}, errFile, d) }()
	var ln net.Listener
	select {
	case ln = <-listeners:
	case code := <-done:
		t.Fatalf("the server exited with %d: %s", code, errText())
	case <-time.After(30 * time.Second):
		t.Fatalf("the server did not listen: %s", errText())
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the server did not stop")
		}
	})
	select {
	case kit = <-kits:
	case <-time.After(30 * time.Second):
		t.Fatalf("the server gave no kit of its sources: %s", errText())
	}
	endpoint := "http://" + ln.Addr().String()
	client = func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := execute(append([]string{"--endpoint", endpoint, "--token", fakeToken}, args...), &out, &errOut, d)
		return code, out.String(), errOut.String()
	}
	for attempt := 0; attempt < 1000; attempt++ {
		if code, _, _ := client("health"); code == 0 {
			return client, kit, ln.Addr()
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the server never became healthy")
	return nil, nil, nil
}

// [REQ-708] [REQ-709] [REQ-710]
// A PostgreSQL server with the data folder of the definitions and secrets reads the organization properties of the folder
// when it starts and holds no lock of it: while it runs, praxium ingest import, secret put, secret rotate and model apply
// write to the folder, and the next run of its sources reads the definitions and the secret they wrote, with no restart.
// The kit keeps the server's own address and its database away from the sources.
func TestSrkAPostgresServerReadsTheFolderWithoutALockAndEachRunSeesTheNewSecret(t *testing.T) {
	api := srkNewAPI(t, srkTok1)
	r := srkNewRig(t)
	if code, out, errOut := modelCmd(t, r.e.w, "apply", "-file", writeModelFile(t, orgModel), "-data-dir", r.e.dataDir); code != exitOK {
		t.Fatalf("apply: %d %s%s", code, out, errOut)
	}
	client, kit, addr := srkServe(t, pgstore.NewTestDatabase(t), "-store-data-dir", r.e.dataDir, "-source-ingestion", "-secrets-key-file", r.keyFile)
	if code, out, errOut := client("types", "get", "PhysicalServer", "--json"); code != 0 || !strings.Contains(out, `"org.management_department"`) {
		t.Fatalf("the organization properties of the folder: %d %s%s", code, out, errOut)
	}
	if kit.self.String() != addr.String() || len(kit.ownDB) == 0 || kit.loc.keyFile != r.keyFile {
		t.Errorf("the kit: self %s (listening %s), %d endpoints of the database", kit.self, addr, len(kit.ownDB))
	}
	host := "127.0.0.1:" + strconv.Itoa(api.srkPort())
	r.srkDefine(srkHTTPSource("src_api", "http://"+host+"/v1", "sec_api"), "src_api")
	r.srkPutToken("sec_api", "src_api", host, srkTok1)
	more := strings.Replace(orgModel, `{"name": "org.introduced_year", "value_type": "integer"}`,
		`{"name": "org.introduced_year", "value_type": "integer"}, {"name": "org.cost_center", "value_type": "string"}`, 1)
	if code, out, errOut := modelCmd(t, r.e.w, "apply", "-file", writeModelFile(t, more), "-data-dir", r.e.dataDir); code != exitOK || !strings.Contains(out, "stored D-") {
		t.Fatalf("model apply while the server runs: %d %s%s", code, out, errOut)
	}
	run, err := kit.beginRun(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = run.Close() }()
	if rows, err := srkRead(t, run, "src_api"); err != nil || rows != 2 || len(run.plans) != 1 {
		t.Fatalf("the first run: %d rows, %d plans, %v", rows, len(run.plans), err)
	}
	api.srkExpect(srkTok2)
	r.e.secOk(srkTok2+"\n", "rotate", "sec_api", "-data-dir", r.e.dataDir, "-secrets-key-file", r.keyFile)
	next, err := kit.beginRun(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = next.Close() }()
	if rows, err := srkRead(t, next, "src_api"); err != nil || rows != 2 {
		t.Fatalf("the run after the rotation: %d rows, %v", rows, err)
	}
	if code, _, _ := client("health"); code != 0 {
		t.Errorf("the server is not healthy after the runs")
	}
}

// [REQ-709]
// The record of the runs of the sources is opened on pools made by the rules of the store: the same connection string,
// and in production the same refusal of a link to another machine that does not check the server, before anything
// connects and without the string.
func TestSrkTheRecordOfRunsIsOpenedByTheRulesOfTheStore(t *testing.T) {
	d := wiring{deps: fixedDeps()}
	d.env.ReadFile = os.ReadFile
	remote := dsnFile(t, "host=db.example.test dbname=praxium password="+secPass+" sslmode=require")
	_, _, err := openIngestStore(context.Background(), pgLink{dsnFile: remote, production: true}, d, partRuns)
	if err == nil || !strings.Contains(err.Error(), "-allow-unverified-db-tls") {
		t.Fatalf("an unchecked link in production: %v", err)
	}
	srkNoValue(t, err.Error(), secPass)
	if _, _, err := openIngestStore(context.Background(), pgLink{dsnFile: "/nowhere/dsn", production: true}, d, partRuns); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a DSN file that is not there: %v", err)
	}
	dsn := pgstore.NewTestDatabase(t)
	if _, _, err := openIngestStore(context.Background(), pgLink{dsnFile: dsnFile(t, dsn), readDSNFile: "/nowhere/read"}, d, partRuns); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a read DSN file that is not there: %v", err)
	}
	st, closeStore, err := openIngestStore(context.Background(), pgLink{dsnFile: dsnFile(t, dsn), readDSNFile: dsnFile(t, dsn), writeConns: 2, readConns: 2, queryConns: 1, newConns: 5}, d, partRuns)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := closeStore(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := st.ReceivePlace(context.Background(), 987654); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Errorf("the record of runs does not answer: %v", err)
	}
}
