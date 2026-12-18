package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The data of these tests is made up: the tokens, the passwords, the hosts (example.test and the loopback) and the
// definitions. Nothing here reaches past the loopback.

const (
	srkTok1 = "srk-fake-token-7c1e"
	srkTok2 = "srk-fake-token-93ad"
	srkTok3 = "srk-fake-token-4be0"
)

// srkAPI is a fake HTTP source on the loopback. It answers the dataset of servers as JSON lines to a request that carries
// the token it expects (Bearer), and 401 to any other; it keeps the tokens it was sent.
type srkAPI struct {
	srv  *httptest.Server
	mu   sync.Mutex
	want string
	got  []string
}

func srkNewAPI(t *testing.T, want string) *srkAPI {
	t.Helper()
	pgconn.TestInParallel(t)
	a := &srkAPI{want: want}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.got = append(a.got, r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer "+a.want || r.URL.Path != "/v1/servers" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body := `{"asset_id":"a1","serial_number":"SN-1","manufacturer":"Acme"}` + "\n" + `{"asset_id":"a2","serial_number":"SN-2","manufacturer":"Acme"}` + "\n"
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *srkAPI) srkPort() int { return a.srv.Listener.Addr().(*net.TCPAddr).Port }

func (a *srkAPI) srkExpect(token string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.want = token
}

func (a *srkAPI) srkTokens() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.got...)
}

// srkHTTPSource is an http source of the dataset ds_servers at base, signed in with the token of the secret (none when
// secret is "").
func srkHTTPSource(id, base, secret string) string {
	auth := `{"kind":"none"}`
	if secret != "" {
		auth = fmt.Sprintf(`{"kind":"bearer","credential":{"secret_id":%q}}`, secret)
	}
	return fmt.Sprintf(`{"version":1,"id":%q,"adapter":"http","connection":{"base_url":%q,"auth":%s},
	  "datasets":[{"id":"ds_servers","request":{"path":"/servers"},"response_format":"json_lines","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"serial_number"},{"name":"manufacturer"}]}]}`, id, base, auth)
}

// srkPGSource is a postgres source of a table at host and port, signed in with the password of the secret.
func srkPGSource(id, host string, port int, secret string) string {
	return fmt.Sprintf(`{"version":1,"id":%q,"adapter":"postgres","connection":{"host":%q,"port":%d,"database":"inventory","credential":{"secret_id":%q},"sslmode":"disable"},
	  "datasets":[{"id":"ds_servers","table":"servers","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial_number"},{"name":"manufacturer"}]}]}`,
		id, host, port, secret)
}

// srkRig is a data folder, a configuration folder and a master key file outside the folder, and the kit of a server that
// would read them; the server's own address and its own database are given by the test.
type srkRig struct {
	t       *testing.T
	e       *secEnv
	keyFile string
	kit     *sourceKit
	// looked are the names the kit looked up.
	looked []string
}

func srkNewRig(t *testing.T) *srkRig {
	t.Helper()
	e := newSecEnv(t)
	e.w.open = systemOpen
	r := &srkRig{t: t, e: e, keyFile: filepath.Join(t.TempDir(), "keys", "master.key")}
	r.kit = &sourceKit{w: e.w, loc: secretLocation{dataDir: e.dataDir, keyFile: r.keyFile}, self: netip.MustParseAddrPort("127.0.0.1:9"),
		rng: kernel.NewSeededRng(3)}
	r.kit.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		r.looked = append(r.looked, host)
		return nil, errors.New("no such host")
	}
	return r
}

// define imports a source and the mapping of its id that reads ds_servers into physical servers.
func (r *srkRig) srkDefine(source, id string) {
	r.t.Helper()
	if code, out, errOut := impImport(r.t, r.e.w, r.e.dataDir, source, impMapping(id, impFeed("f_"+id, "ds_servers"))); code != exitOK {
		r.t.Fatalf("import: %d %s%s", code, out, errOut)
	}
}

// putToken puts a token secret for the source at host:port.
func (r *srkRig) srkPutToken(id, scope, hostPort, token string) {
	r.t.Helper()
	r.e.secOk(token+"\n", "put", id, "-kind", "token", "-data-dir", r.e.dataDir, "-secrets-key-file", r.keyFile, "-scope", scope, "-host", hostPort)
}

// begin starts a run that must start.
func (r *srkRig) srkBegin() *sourceRun {
	r.t.Helper()
	run, err := r.kit.beginRun(context.Background(), nil)
	if err != nil {
		r.t.Fatalf("the run does not start: %v", err)
	}
	r.t.Cleanup(func() { _ = run.Close() })
	return run
}

// srkRead reads the one dataset of the source with the run's reader and gives the rows and the error.
func srkRead(t *testing.T, run *sourceRun, sourceID string) (int, error) {
	t.Helper()
	rd, err := run.reader(sourceID)
	if err != nil {
		return 0, err
	}
	rows := 0
	for p, err := range rd.ReadPages(context.Background(), sourceID, run.sources[sourceID].Datasets[0], ingest.PageOptions{}) {
		if err != nil {
			return rows, err
		}
		rows += len(p.Rows)
	}
	return rows, nil
}

// srkNoValue fails when a text holds one of the values.
func srkNoValue(t *testing.T, text string, values ...string) {
	t.Helper()
	for _, v := range values {
		if strings.Contains(text, v) {
			t.Errorf("the text holds a value of a secret: %s", text)
		}
	}
}

// srkWriteFile writes a file of the test.
func srkWriteFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
