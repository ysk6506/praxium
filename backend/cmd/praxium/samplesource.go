package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/worldgen"
)

// `praxium sample-source` (REQ-419, ADR-0200): a small synthetic world of the worldgen served as a read-only HTTP API (a token is asked for, one
// path pages by a page number and gives the total, the other gives the address of the next page in its body), the SQL that puts the same world
// into a PostgreSQL database with a role that can only read it, and the definitions of a source and of a mapping that read it. The guides, the
// checks and the end-to-end tests use it, so nobody needs a real system to try a source.

const sampleSourceHelp = `Serves a small synthetic data center as a source to try: an HTTP API that only reads, the SQL that makes the same data in PostgreSQL, and the
definitions that read either of them. Everything is invented; the secret of the API is made here and kept in a file, and never printed.
  praxium sample-source serve [flags]        the read-only HTTP API
  praxium sample-source sql [flags]          the SQL for PostgreSQL (tables, rows, and a role that can only read)
  praxium sample-source definitions <http-source|postgres-source|mapping> [flags]

flags (every command):
  -seed N              seed of the world (default 1)
  -scale N             size of the world, from 500 (default 500)
flags of serve:
  -addr HOST:PORT      where to listen (default 127.0.0.1:8099; a loopback address, so the source needs no TLS)
  -secret-file FILE    the file with the secret of the API client; made with a random value (mode 0600) when it is not there
flags of sql:
  -schema NAME         the schema of the tables (default sample)
  -role NAME           the role that can only read them (default sample_reader); it has no password here: set it with ALTER ROLE
flags of definitions:
  -base-url URL        http-source: the address of the API (default http://127.0.0.1:8099/v1)
  -host HOST -port N -database NAME -schema NAME   postgres-source: where the database is (defaults 127.0.0.1, 5432, postgres, sample)
  -secret ID           the id of the secret the source asks for (default sec_sample)

The API: POST /v1/oauth2/token (form: grant_type=client_credentials, client_id=sample-client, client_secret) gives {"access_token", "expires_in"};
GET /v1/racks?page=N&page_size=M gives {"items", "total"}; GET /v1/servers?page_size=M&after=ID gives {"items", "next"} (next is the address of the
next page, null on the last). Every other method is refused. The secret of the source is the client secret as password with the user sample-client.

example:
  praxium sample-source serve -secret-file /tmp/sample.secret &
  praxium sample-source definitions http-source > source.json
  praxium sample-source definitions mapping > mapping.json
  praxium secret put sec_sample ...    (kind password: user sample-client, the password in /tmp/sample.secret)
`

const (
	sampleClientID    = "sample-client"
	sampleMinScale    = 500
	sampleDefaultPage = 50
	sampleMaxPage     = 500
	sampleTokenLife   = time.Hour
	sampleDefaultAddr = "127.0.0.1:8099"
)

type sampleRack struct {
	ID       string `json:"rack_id"`
	Name     string `json:"name"`
	AssetTag string `json:"asset_tag"`
	TotalU   int    `json:"total_u"`
}

type sampleServer struct {
	ID           string `json:"asset_id"`
	Name         string `json:"name"`
	Manufacturer string `json:"manufacturer"`
	Serial       string `json:"serial_number"`
	RackID       string `json:"rack_id"`
	PowerState   string `json:"power_state"`
}

// sampleWorld is the part of the synthetic world the sample source gives: the racks, and the servers that stand in them.
type sampleWorld struct {
	Racks   []sampleRack
	Servers []sampleServer
}

// sampleWorldOf generates the world of the seed and takes the racks and the physical servers of its truth, in the order of their ids.
func sampleWorldOf(seed uint64, scale int64) (sampleWorld, error) {
	reg, err := model.LoadStandard()
	if err != nil {
		return sampleWorld{}, err
	}
	p := worldgen.DefaultParams(seed, scale)
	w, err := worldgen.Build(reg, p)
	if err != nil {
		return sampleWorld{}, kernel.Errorf(kernel.CodeInvalidValue, "%v", err)
	}
	st := worldgen.NewMemStore()
	if _, err := w.Run(st, worldgen.RunOptions{Truth: true}); err != nil {
		return sampleWorld{}, err
	}
	var out sampleWorld
	err = worldgen.ReadTruth(strings.NewReader(st.Text(worldgen.TruthFile)), func(rec *worldgen.Record) error {
		switch {
		case rec.Kind == "object" && rec.Type == "ot.rack":
			out.Racks = append(out.Racks, sampleRack{ID: rec.ID, Name: propText(rec, "name"), AssetTag: propText(rec, "asset_tag"), TotalU: propInt(rec, "total_u")})
		case rec.Kind == "object" && rec.Type == "ot.physical_server":
			rack, _, _ := strings.Cut(rec.ID, "/")
			out.Servers = append(out.Servers, sampleServer{ID: rec.ID, Name: propText(rec, "name"), Manufacturer: propText(rec, "manufacturer"),
				Serial: propText(rec, "serial_number"), RackID: rack, PowerState: propText(rec, "power_state")})
		}
		return nil
	})
	if err != nil {
		return sampleWorld{}, err
	}
	sort.Slice(out.Racks, func(i, j int) bool { return out.Racks[i].ID < out.Racks[j].ID })
	sort.Slice(out.Servers, func(i, j int) bool { return out.Servers[i].ID < out.Servers[j].ID })
	return out, nil
}

func propText(rec *worldgen.Record, name string) string {
	var s string
	if raw, ok := rec.Props[name]; ok && json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

func propInt(rec *worldgen.Record, name string) int {
	var n int
	if raw, ok := rec.Props[name]; ok && json.Unmarshal(raw, &n) == nil {
		return n
	}
	return 0
}

// sampleAPI is the read-only API of the sample world.
type sampleAPI struct {
	world  sampleWorld
	secret string
	now    func() time.Time
	token  func() string
	mu     sync.Mutex
	tokens map[string]time.Time
}

func newSampleAPI(w sampleWorld, secret string, now func() time.Time, token func() string) *sampleAPI {
	return &sampleAPI{world: w, secret: secret, now: now, token: token, tokens: map[string]time.Time{}}
}

func (a *sampleAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v1/oauth2/token":
		a.issue(w, r)
	case "/v1/racks":
		a.read(w, r, a.racks)
	case "/v1/servers":
		a.read(w, r, a.servers)
	default:
		sampleReply(w, http.StatusNotFound, map[string]any{"error": "not_found"})
	}
}

func sampleReply(w http.ResponseWriter, status int, body any) {
	text, _ := json.Marshal(body)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(text)))
	w.WriteHeader(status)
	_, _ = w.Write(text)
}

// issue gives a token to the client of the sample, the way an OAuth 2.0 client-credentials request is answered.
func (a *sampleAPI) issue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		sampleReply(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<14)
	if err := r.ParseForm(); err != nil || r.PostForm.Get("grant_type") != "client_credentials" {
		sampleReply(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}
	id, secret := r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	if u, p, ok := r.BasicAuth(); ok {
		id, secret = u, p
	}
	if subtle.ConstantTimeCompare([]byte(id), []byte(sampleClientID)) != 1 || subtle.ConstantTimeCompare([]byte(secret), []byte(a.secret)) != 1 {
		sampleReply(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
		return
	}
	tok := a.token()
	a.mu.Lock()
	a.tokens[tok] = a.now().Add(sampleTokenLife)
	a.mu.Unlock()
	sampleReply(w, http.StatusOK, map[string]any{"access_token": tok, "token_type": "Bearer", "expires_in": int(sampleTokenLife.Seconds())})
}

// read answers a read of a list with the bearer token it asked for; anything but GET is refused.
func (a *sampleAPI) read(w http.ResponseWriter, r *http.Request, list func(*http.Request) (any, int, string)) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		sampleReply(w, http.StatusMethodNotAllowed, map[string]any{"error": "read_only"})
		return
	}
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	a.mu.Lock()
	until, known := a.tokens[tok]
	a.mu.Unlock()
	if !ok || !known || !a.now().Before(until) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		sampleReply(w, http.StatusUnauthorized, map[string]any{"error": "invalid_token"})
		return
	}
	body, status, _ := list(r)
	sampleReply(w, status, body)
}

func samplePage(r *http.Request) (int, bool) {
	v := r.URL.Query().Get("page_size")
	if v == "" {
		return sampleDefaultPage, true
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && n >= 1 && n <= sampleMaxPage
}

// racks pages by a page number (from 1) and tells the total number of racks.
func (a *sampleAPI) racks(r *http.Request) (any, int, string) {
	size, ok := samplePage(r)
	page := 1
	if v := r.URL.Query().Get("page"); v != "" {
		var err error
		if page, err = strconv.Atoi(v); err != nil || page < 1 {
			ok = false
		}
	}
	if !ok {
		return map[string]any{"error": "invalid_paging"}, http.StatusBadRequest, ""
	}
	from := min((page-1)*size, len(a.world.Racks))
	to := min(from+size, len(a.world.Racks))
	return map[string]any{"items": a.world.Racks[from:to], "total": len(a.world.Racks), "page": page, "page_size": size}, http.StatusOK, ""
}

// servers pages after the id of the last server of the page before, and gives the address of the next page in its body.
func (a *sampleAPI) servers(r *http.Request) (any, int, string) {
	size, ok := samplePage(r)
	if !ok {
		return map[string]any{"error": "invalid_paging"}, http.StatusBadRequest, ""
	}
	after := r.URL.Query().Get("after")
	from := sort.Search(len(a.world.Servers), func(i int) bool { return a.world.Servers[i].ID > after })
	to := min(from+size, len(a.world.Servers))
	var next any
	if to < len(a.world.Servers) {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		next = fmt.Sprintf("%s://%s/v1/servers?page_size=%d&after=%s", scheme, r.Host, size, urlQuery(a.world.Servers[to-1].ID))
	}
	return map[string]any{"items": a.world.Servers[from:to], "next": next}, http.StatusOK, ""
}

func urlQuery(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '.', c == '_':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// sampleFlags are the flags the commands share.
type sampleFlags struct {
	seed                              uint64
	scale                             int64
	addr, secretFile                  string
	schema, role                      string
	baseURL, host, database, secretID string
	port                              int
	kind                              string
}

func sampleFlagSet(name string, f *sampleFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("sample-source "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Uint64Var(&f.seed, "seed", 1, "")
	fs.Int64Var(&f.scale, "scale", sampleMinScale, "")
	fs.StringVar(&f.addr, "addr", sampleDefaultAddr, "")
	fs.StringVar(&f.secretFile, "secret-file", "", "")
	fs.StringVar(&f.schema, "schema", "sample", "")
	fs.StringVar(&f.role, "role", "sample_reader", "")
	fs.StringVar(&f.baseURL, "base-url", "http://"+sampleDefaultAddr+"/v1", "")
	fs.StringVar(&f.host, "host", "127.0.0.1", "")
	fs.IntVar(&f.port, "port", 5432, "")
	fs.StringVar(&f.database, "database", "postgres", "")
	fs.StringVar(&f.secretID, "secret", "sec_sample", "")
	return fs
}

// runSampleSource handles `praxium sample-source`.
func runSampleSource(args []string, stdout, stderr io.Writer, w wiring) int {
	if len(args) == 0 {
		return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "sample-source needs serve, sql or definitions"), "sample-source")
	}
	sub, rest := args[0], args[1:]
	var f sampleFlags
	if sub == "definitions" && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		f.kind, rest = rest[0], rest[1:] // the kind comes before the flags, which the flag package would stop at
	}
	fs := sampleFlagSet(sub, &f)
	if err := fs.Parse(rest); err != nil {
		return usageFail(stderr, flagProblem(err), "sample-source")
	}
	var err error
	switch sub {
	case "serve":
		err = sampleServe(&f, fs, stderr, w)
	case "sql":
		err = sampleSQLOut(&f, fs, stdout)
	case "definitions":
		err = sampleDefinitionsOut(&f, fs, stdout)
	default:
		err = kernel.Errorf(kernel.CodeInvalidValue, "sample-source has no command %q (serve, sql, definitions)", sub)
	}
	switch {
	case err == nil:
		return exitOK
	case kernel.CodeOf(err) == kernel.CodeInvalidValue:
		return usageFail(stderr, err, "sample-source")
	}
	printFailure(stderr, err)
	return exitFailure
}

func (f *sampleFlags) check(fs *flag.FlagSet, wantArgs int) error {
	switch {
	case fs.NArg() != wantArgs:
		return kernel.Errorf(kernel.CodeInvalidValue, "unexpected arguments %v", fs.Args())
	case f.scale < sampleMinScale:
		return kernel.Errorf(kernel.CodeInvalidValue, "-scale is %d or more", sampleMinScale)
	}
	return nil
}

func sampleServe(f *sampleFlags, fs *flag.FlagSet, stderr io.Writer, w wiring) error {
	if err := f.check(fs, 0); err != nil {
		return err
	}
	if f.secretFile == "" {
		return kernel.Errorf(kernel.CodeInvalidValue, "serve needs -secret-file <file>: the file the secret of the API client is kept in (it is made when it is not there)")
	}
	host, _, err := net.SplitHostPort(f.addr)
	if err != nil {
		return kernel.Errorf(kernel.CodeInvalidValue, "-addr %q is not HOST:PORT", f.addr)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return kernel.Errorf(kernel.CodeInvalidValue, "-addr is a loopback address (127.0.0.1 or ::1): the sample API has no TLS and is not for a network")
	}
	secret, err := sampleSecret(f.secretFile, randomOf(w))
	if err != nil {
		return err
	}
	world, err := sampleWorldOf(f.seed, f.scale)
	if err != nil {
		return err
	}
	ln, err := w.listen(f.addr)
	if err != nil {
		return err
	}
	stop, cancel := w.signals()
	defer cancel()
	api := newSampleAPI(world, secret, w.clock.Now, func() string { return randomOf(w)(24) })
	srv := &http.Server{Handler: api, ReadHeaderTimeout: 10 * time.Second}
	go func() { <-stop.Done(); _ = srv.Shutdown(context.Background()) }()
	logger(stderr).Info("sample source listening", "addr", ln.Addr().String(), "racks", len(world.Racks), "servers", len(world.Servers))
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// sampleSecret reads the secret of the API client from its file, or makes the file with a random one. It is never printed.
func sampleSecret(path string, random func(int) string) (string, error) {
	raw, err := os.ReadFile(path)
	if err == nil {
		if s := strings.TrimSpace(string(raw)); s != "" {
			return s, nil
		}
		return "", kernel.Errorf(kernel.CodeInvalidValue, "the secret file %s is empty; remove it and a new secret is made", path)
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	s := random(24)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err = file.WriteString(s + "\n"); err != nil {
		_ = file.Close()
		return "", err
	}
	return s, file.Close()
}

func sampleSourceHelpEntries(out map[string]helpEntry) {
	out["sample-source"] = helpEntry{usage: "usage: praxium sample-source serve|sql|definitions [flags]", body: sampleSourceHelp}
}
