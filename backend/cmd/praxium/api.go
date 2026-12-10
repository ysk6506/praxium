package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/cli"
	"github.com/ysk6506/praxium/backend/internal/devauth"
	"github.com/ysk6506/praxium/backend/internal/devload"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/mcpapi"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// exitFailure is the exit code of a command that was understood and failed.
const exitFailure = 1

// wiring is everything the commands that talk to the outside world need on top of the kernel's parts:
// the environment and files, the listener and the stop signal of the server, and the client's HTTP client. The tests pass fixed ones.
type wiring struct {
	deps
	env cli.Env
	// listen opens the server's listener; signals gives the context that ends on a stop signal.
	listen  func(addr string) (net.Listener, error)
	signals func() (context.Context, context.CancelFunc)
	// client is the HTTP client of the client commands; nil means a default one.
	client *http.Client
	// open opens a truth file for the development loader; nil means the whole file read through env.
	open func(path string) (io.ReadCloser, error)
	// random gives n random bytes as hex for the secrets of access tokens; nil means the kernel's entropy.
	random func(n int) string
	// webBuilt says whether the program has the web UI inside; nil means ask the embedded files.
	webBuilt func() bool
	// stdin is where `praxium secret` reads a value that is piped in; nil means nothing is piped in.
	stdin io.Reader
	// configDir gives the user's configuration folder, where the master key file of a data folder is kept by default;
	// nil means the operating system's (os.UserConfigDir). The tests give a temporary folder.
	configDir func() (string, error)
	// sourcesReady is given the assembly of the sources of a server started with -source-ingestion, once it listens
	// (ADR-0133); nil gives it to no one. The tests take it here.
	sourcesReady func(*sourceKit)
	// ingestReady is given the service of the runs of a server started with -source-ingestion, before it takes the runs over
	// (ADR-0134); nil gives it to no one. The tests take it here.
	ingestReady func(*ingestsvc.Service)
	// hostname gives the name of the machine, the default name a server holds the runs of the sources as; nil is the system's.
	hostname func() (string, error)
	// pgModels is the model provider the PostgreSQL store is opened with; nil is the store's own (the standard model with its query
	// schema). The tests give one without the query schema, which saves the two seconds a KG costs for it.
	pgModels pgstore.ModelProvider
	// ticks gives the ticks a server follows the head of the definitions at, every period (ADR-0162), and the function that stops them;
	// nil follows only when a reload is asked. The tests give their own channel.
	ticks func(every time.Duration) (<-chan time.Time, func())
	// serverLock is the times of the lock of the server on a PostgreSQL store (ADR-0212); zero is the defaults. The tests that make
	// two servers on one database give the second its own key, or a short wait.
	serverLock pgconn.ServerLockOptions
	// pools counts the sets of pools the server opens (dbconns.go); runServer makes it when there is none.
	pools *poolCount
}

// systemWiring is the wiring of the real process.
func systemWiring() wiring {
	return wiring{
		deps:   deps{clock: kernel.SystemClock{}, ids: kernel.NewRandomIDs(kernel.NewSystemRng())},
		env:    cli.Env{Lookup: kernel.LookupEnv, ReadFile: os.ReadFile},
		open:   systemOpen,
		stdin:  os.Stdin,
		listen: func(addr string) (net.Listener, error) { return net.Listen("tcp", addr) },
		signals: func() (context.Context, context.CancelFunc) {
			return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		},
		ticks: func(every time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(every)
			return t.C, t.Stop
		},
	}
}

// execute runs a command line: the commands of the API and its client first, then everything run knows.
func execute(args []string, stdout, stderr io.Writer, w wiring) int {
	if code, handled := runHelp(args, stdout, stderr); handled {
		return code
	}
	if code, handled := runNotYet(args, stderr); handled {
		return code
	}
	if len(args) > 0 {
		if code, handled := runCommand(args, stdout, stderr, w); handled {
			return code
		}
	}
	return run(args, stdout, stderr, w.deps)
}

// runCommand handles the commands that are more than a bare role name; handled is false for everything else.
func runCommand(args []string, stdout, stderr io.Writer, w wiring) (code int, handled bool) {
	// the commands that take the words after their own name
	commands := map[string]func([]string, io.Writer, io.Writer, wiring) int{
		"local": runLocal, "dev": runDev, "ingest": runIngest, "model": runModel, "definitions": runDefinitions, "secret": runSecret, "falkordb": runFalkorDB, "bench": runBench, "sample-source": runSampleSource,
		"contract": func(a []string, o, e io.Writer, _ wiring) int { return runContract(a, o, e) },
	}
	switch run, isCommand := commands[args[0]]; {
	case isOfflineAdmin(args):
		return runAdminOffline(args, stdout, stderr, w), true
	case args[0] == "api":
		return runAPICommand(args, stdout, stderr, w)
	case isCommand:
		return run(args[1:], stdout, stderr, w), true
	case len(args) > 1 && args[0] == "kg" && args[1] == "export":
		return runKGExport(args[2:], stdout, stderr, w), true
	case cli.IsClientCommand(args[0]) || cli.IsClientFlag(args[0]):
		return cli.Run(args, w.env, stdout, stderr, w.client), true
	}
	return 0, false
}

// runAPICommand handles `praxium api ...`: serve and routes run, an unknown word is a usage error, and help
// (or no word) is left to the help handler.
func runAPICommand(args []string, stdout, stderr io.Writer, w wiring) (int, bool) {
	if len(args) < 2 || helpFlagWord(args[1]) {
		return 0, false
	}
	if args[1] == "serve" || args[1] == "routes" {
		return runAPI(args[1:], stdout, stderr, w), true
	}
	return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "api has no command %q", args[1]), "api"), true
}

// envDevToken names the variable that may carry the development token; the
// token file flag is the safer way and wins over it.
const envDevToken = "PRAXIUM_DEV_TOKEN"

// runAPI handles `praxium api serve` and `praxium api routes`; runCommand sends nothing else here.
func runAPI(args []string, stdout, stderr io.Writer, d wiring) int {
	if args[0] == "routes" {
		return runRoutes(args[1:], stdout, stderr)
	}
	if err := serveAPI(args[1:], stderr, d); err != nil {
		fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
		var bad usageProblem
		if errors.As(err, &bad) {
			fmt.Fprintf(stderr, "%s\nFor details: praxium api serve --help\n", apiServeUsage)
		}
		return exitFailure
	}
	return exitOK
}

// runRoutes prints the routes the server registers, for the conformance check.
func runRoutes(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] != "--json" {
		return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "api routes wants --json"), "api routes")
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(map[string]any{"routes": httpapi.Routes()}); err != nil {
		fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
		return exitFailure
	}
	return exitOK
}

type serveOptions struct {
	addr, mode, tokenFile, subject, roles string
	// truth is a developer convenience of development mode (production never starts): a truth file of the generator
	// to load into the development store. It is not the ingestion pipeline (ADR-0027).
	truth string
	// store is "memory" (the default), "postgres" or "file"; storeDSNFile is the file that holds the PostgreSQL DSN and
	// storeDataDir the data folder of the file store.
	store, storeDSNFile, storeDataDir string
	// storeReadDSNFile is the file with the connection string of the read pool (-store postgres; empty: the one in
	// storeDSNFile); the sizes are those of the three pools and the most new connections a second (0: the default).
	storeReadDSNFile                                                string
	storeWriteConns, storeReadConns, storeQueryConns, storeNewConns int
	// web is whether the server also serves the embedded web UI at / (ADR-0035).
	web bool
	// tlsCert and tlsKey are the files of the certificate and key the server speaks TLS with; behindProxy says that a
	// reverse proxy in front ends TLS and appends the caller's address to X-Forwarded-For (ADR-0044).
	tlsCert, tlsKey      string
	behindProxy          bool
	allowUnverifiedDBTLS bool // production may use a PostgreSQL link to another machine that does not check the server (ADR-0064)
	// mcp are the flags of the MCP interface (mcp.go).
	mcp mcpOptions
	// sources are the flags of the reading of sources (sourceflags.go, ADR-0133).
	sources sourceOptions
	// falkor are the flags of the copy of the KGs into FalkorDB after each run the server drives (falkor.go, ADR-0172).
	falkor falkorOptions
	// queries are the flags of the queries that people write (querydesk.go, ADR-0186).
	queries queriesOptions
	// audit are the flags of the audit record and of the age of secrets (auditwire.go, ADR-0194).
	audit auditOptions
	// devFlag is the first development-only flag that was given (without its dash), "" when none was.
	devFlag string
	// modeSet is whether -mode was on the command line: a start with no -mode at all is told how to get going.
	modeSet bool
	// definitionsPoll is how often a PostgreSQL server with a data folder follows the head of the definitions (ADR-0162); 0 only when a
	// reload is asked.
	definitionsPoll time.Duration
	soloApproval    bool // -solo-approval (REQ-236)
	autoMerge       bool // -auto-merge (REQ-221)
}

// usageProblem is an error of the command line of api serve: the message is followed by the usage line.
type usageProblem struct{ error }

func (e usageProblem) Unwrap() error { return e.error }

func newServeFlags(o *serveOptions) *flag.FlagSet {
	fs := flag.NewFlagSet("api serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.addr, "addr", "127.0.0.1:8080", "where to listen, host:port")
	fs.StringVar(&o.mode, "mode", devauth.ModeProduction, "development or production (built-in authentication; needs -store file or postgres)")
	fs.StringVar(&o.tokenFile, "dev-token-file", "", "development mode: the file that holds the access token (at least 16 characters; environment PRAXIUM_DEV_TOKEN works too)")
	fs.StringVar(&o.subject, "dev-subject", "dev-user", "development mode: the subject a caller with the token is")
	fs.StringVar(&o.roles, "dev-roles", "viewer", "development mode: the roles of that subject, comma separated")
	fs.StringVar(&o.truth, "dev-truth", "", "development mode: a truth file of praxium worldgen to load into the KG before serving")
	fs.StringVar(&o.store, "store", storeMemory, "memory, postgres or file")
	fs.StringVar(&o.storeDSNFile, "store-dsn-file", "", "-store postgres: the file that holds the connection string")
	addPoolFlags(fs, o)
	fs.BoolVar(&o.web, "web", true, "serve the web UI at / (false: the API only)")
	fs.StringVar(&o.storeDataDir, "store-data-dir", "", "-store file: the data folder that keeps the KG (and, in production, the users and tokens); "+
		"-store postgres: the data folder of the definitions and secrets, which the server only reads, without a lock")
	fs.StringVar(&o.tlsCert, "tls-cert", "", "the PEM file of the TLS certificate; with -tls-key the server speaks HTTPS")
	fs.StringVar(&o.tlsKey, "tls-key", "", "the PEM file of the TLS private key")
	fs.BoolVar(&o.behindProxy, "behind-proxy", false, "a reverse proxy in front ends TLS and sets X-Forwarded-For; allows plain HTTP on a non-loopback address")
	addMCPFlags(fs, &o.mcp, false)
	addSourceFlags(fs, &o.sources)
	serverSoloFlag(fs, &o.soloApproval)
	fs.BoolVar(&o.autoMerge, "auto-merge", false, "the server merges the approved proposals of the merge queue itself, in the order of the queue, each one that is ready (its approvals met, its migration written); "+
		"the first run of what a change of a high risk grade reaches still waits for its review")
	addFalkorFlags(fs, &o.falkor)
	addQueryFlags(fs, &o.queries)
	addAuditFlags(fs, &o.audit)
	fs.DurationVar(&o.definitionsPoll, "definitions-poll", defaultDefinitionsPoll, "-store postgres with -store-data-dir: how often the server looks whether the head "+
		"of the definitions changed and follows it without a restart (0: only when POST /v1/definitions:reload asks)")
	fs.BoolVar(&o.allowUnverifiedDBTLS, "allow-unverified-db-tls", false, "production mode: allow a PostgreSQL connection to another machine that does not check the server certificate (the start log warns)")
	return fs
}

func parseServe(args []string) (serveOptions, error) {
	var o serveOptions
	fs := newServeFlags(&o)
	if err := fs.Parse(args); err != nil {
		return o, usageProblem{kernel.Wrap(kernel.CodeInvalidValue, flagProblem(err), "bad flags for api serve")}
	}
	noteMCPFlags(fs, &o.mcp)
	fs.Visit(func(f *flag.Flag) {
		o.modeSet = o.modeSet || f.Name == "mode"
		if o.devFlag == "" && strings.HasPrefix(f.Name, "dev-") {
			o.devFlag = f.Name
		}
	})
	if fs.NArg() != 0 {
		return o, usageProblem{kernel.Errorf(kernel.CodeInvalidValue, "api serve takes no arguments")}
	}
	if o.definitionsPoll < 0 {
		return o, usageProblem{kernel.Errorf(kernel.CodeInvalidValue, "-definitions-poll wants a duration of 0 or more")}
	}
	return o, nil
}

func serveAPI(args []string, stderr io.Writer, d wiring) error {
	o, err := parseServe(args)
	if err != nil {
		return err
	}
	if err := checkMode(o, d); err != nil {
		return err
	}
	if err := checkSourceFlags(o); err != nil {
		return err
	}
	if err := checkQueryFlags(o); err != nil {
		return err
	}
	if err := checkAuditFlags(o); err != nil {
		return err
	}
	plan := serverPlan{opts: o}
	if strings.ToLower(strings.TrimSpace(o.mode)) == devauth.ModeProduction {
		plan.auth = productionAuth(o, d)
	} else if plan.authn, err = authenticatorFor(o, d); err != nil {
		return err
	}
	plan.load = func(ctx context.Context, store graph.Store, reg *model.Registry) (*devload.Report, error) {
		return loadTruth(ctx, store, reg, d, o.truth, 0)
	}
	return runServer(plan, stderr, d)
}

// serverPlan is what one start of the server needs. `api serve` and `local` both build one and share runServer, so
// the store, the server and the shutdown are assembled in one place.
type serverPlan struct {
	opts serveOptions
	// authn is the development authenticator; auth, when set, builds the authentication of a production server over
	// the store once it is open, and wins.
	authn access.Authenticator
	auth  func(ctx context.Context, store graph.Store, log *slog.Logger) (authKit, error)
	// load fills the store before the server answers; nil, or a nil report, loads nothing.
	load func(ctx context.Context, store graph.Store, reg *model.Registry) (*devload.Report, error)
	// listenFirst takes the address before the load, so a taken port fails at once; the default loads first.
	listenFirst bool
	// ready is called once the server listens and the load is done, with where it listens and what was loaded.
	ready func(addr net.Addr, loaded *devload.Report)
}

// runServer opens the store, loads, takes the address and serves until the stop signal. A plan with listenFirst takes
// the address before the load, so a taken port fails at once and not after a long load. The stop signal also ends a
// load in progress.
func runServer(p serverPlan, stderr io.Writer, d wiring) error {
	tlsCfg, err := tlsConfigFor(p.opts, d)
	if err != nil {
		return err
	}
	log := logger(stderr)
	stopCtx, stop := d.signals()
	defer stop()
	if d.pools == nil {
		d.pools = &poolCount{}
	}
	h := &holder{}
	store, closeStore, err := openStoreWith(stopCtx, p.opts, d, log, h.models)
	if err != nil {
		return err
	}
	defer closeLogged(closeStore, log)
	// One server at a time on a PostgreSQL database (ADR-0212): before anything is read or written, the lock of the server is taken, and a
	// second server is refused. The server stops when it loses the lock to another.
	stopCtx, lockLost, releaseLock, err := holdServerLock(stopCtx, store, d, log)
	if err != nil {
		return err
	}
	defer releaseLock()
	// The definitions are read once the store is open, so the folder of a file store is ours (its lock is held) and no change of
	// the definitions can come between the read and the start. A PostgreSQL server reads its folder without a lock and follows its
	// head when it starts: the KGs are brought to the set it holds before it answers (ADR-0133, ADR-0152). A change written later is
	// seen at the next start.
	follow, err := followAtStart(stopCtx, p, d, h, store, log)
	if err != nil {
		return err
	}
	resumeWork(stopCtx, store, log)
	reg := h.registry()
	kit, err := authFor(stopCtx, p, d, store, log)
	if err != nil {
		return err
	}
	defer closeLogged(kit.close, log)
	var lease addrLease
	defer lease.release()
	if p.listenFirst {
		if err = lease.take(d, p.opts.addr); err != nil {
			return err
		}
	}
	rep, err := loadFor(stopCtx, p, store, reg, log)
	if err != nil {
		return err
	}
	if err = lease.take(d, p.opts.addr); err != nil {
		return err
	}
	// the service of the runs is closed before the record of runs, the authentication and the store, which it uses (ADR-0134)
	d, runs := holdService(d)
	d, theKit := holdKit(d)
	served := servedStore{store: store, reg: reg, log: log, held: h, follow: follow, records: &recordsHolder{}}
	served.keepControl(kit, p.opts.audit, d, log)
	closeRuns, err := serveRuns(stopCtx, p, d, lease.ln.Addr(), &served)
	if err != nil {
		return err
	}
	defer closeRuns()
	defer startPolling(stopCtx, p, d, follow, log)()
	srv, err := newServer(p, kit, d, served, runs(), theKit())
	if err != nil {
		return err
	}
	defer startAuditJobs(stopCtx, served.jobs)()
	if tlsCfg != nil {
		lease.ln = tls.NewListener(lease.ln, tlsCfg)
	}
	ln := lease.ln
	log.Info("praxium api listening", slog.String("addr", ln.Addr().String()), slog.String("mode", p.opts.mode),
		slog.Bool("dev_auth", p.authn != nil), slog.String("auth", kit.name), slog.Bool("tls", tlsCfg != nil),
		slog.String("store", p.opts.store), slog.Int("db_pool_sets", d.pools.sets()), slog.Int("db_connections_max", d.pools.maxConnections(p.opts)), slog.Bool("mcp", p.opts.mcp.enabledFor(p.opts.mode)), slog.String("web_ui", uiState(p.opts)), slog.String("version", version))
	p.announce(ln.Addr(), rep)
	lease.serving = true
	err = srv.Serve(stopCtx, ln)
	if lost := lockLost(); lost != nil {
		return lost
	}
	return err
}

// announce calls the plan's ready, when it has one.
func (p serverPlan) announce(addr net.Addr, loaded *devload.Report) {
	if p.ready != nil {
		p.ready(addr, loaded)
	}
}

// modelFolder is the data folder whose definitions the server reads: that of the file store, or the folder of the
// definitions and secrets of a PostgreSQL server (ADR-0133). The memory store has none (ADR-0053), so it serves the
// standard model, and so does a PostgreSQL server started without a folder.
func modelFolder(o serveOptions) string {
	if o.store == storeFile || o.store == storePostgres {
		return o.storeDataDir
	}
	return ""
}

// authFor settles who may call the server: the built-in authentication of a production plan, else the development
// authenticator (nil: only the open routes answer).
func authFor(ctx context.Context, p serverPlan, d wiring, store graph.Store, log *slog.Logger) (authKit, error) {
	var kit authKit
	if p.auth != nil {
		var err error
		if kit, err = p.auth(ctx, store, log); err != nil {
			return kit, err
		}
	} else {
		kit = authKit{authn: p.authn, name: "none", close: func() error { return nil }}
		if p.authn != nil {
			kit.name = "development"
		}
	}
	if kit.audit == nil {
		kit.audit = auditLogFor(store, d, log)
	}
	return kit, nil
}

// closeLogged closes the store; the file store takes its last snapshot here, so a failure is worth a line.
func closeLogged(closeStore func() error, log *slog.Logger) {
	if err := closeStore(); err != nil {
		log.Error("praxium store did not close cleanly", slog.String("error", err.Error()))
	}
}

// loadFor runs the plan's load and says what it loaded.
func loadFor(ctx context.Context, p serverPlan, store graph.Store, reg *model.Registry, log *slog.Logger) (*devload.Report, error) {
	if p.load == nil {
		return nil, nil
	}
	rep, err := p.load(ctx, store, reg)
	if rep != nil {
		log.Info("praxium dev truth loaded", slog.Int64("objects", rep.Objects), slog.Int64("links", rep.Links), slog.String("version", rep.VersionID))
	}
	return rep, err
}

// newServer wires the API server over the store. runs is the service of the runs of the sources, which the routes of the runs are the
// transport of (ADR-0135), or nil when the server was not started with -source-ingestion: it then has no such service, which the routes
// say by their own problem code.
func newServer(p serverPlan, kit authKit, d wiring, on servedStore, runs *ingestsvc.Service, sources *sourceKit) (*httpapi.Server, error) {
	store, reg, log := on.store, on.reg, on.log
	queries, err := query.New(store, reg, d.clock)
	if err != nil {
		return nil, err
	}
	queries = observeRuns(queries, on.queries, runs, d.clock.Now)
	var info func() mcpapi.Info
	if on.held != nil {
		info = on.held.mcpInfo
	}
	var held func() *model.Registry
	if on.held != nil {
		held = on.held.registry
	}
	src := mcpSourceOf(queries, store, reg, held, on.queries, mcpGate{log: log, grants: kit.grants, now: d.clock.Now, cap: p.opts.mcp.grantCap()})
	src.info, src.cypher = info, on.graphs.reader()
	mounts, err := mcpMounts(p, kit, d, log, reg, src)
	if err != nil {
		return nil, err
	}
	cfg := httpapi.Config{
		Mounts:   mounts,
		Registry: reg, Authenticator: kit.authn, Directory: kit.dir, Limiter: kit.limiter, TrustProxy: p.opts.behindProxy,
		Clock: d.clock, IDs: d.ids, Logger: log, Version: version, Queries: queries, KGs: store, UI: uiFor(p.opts), Events: on.events, EventsFed: runs != nil,
	}
	if on.held != nil {
		cfg.Model = on.held.registry
	}
	if on.follow != nil {
		cfg.Definitions = definitionsDesk{f: on.follow, h: on.held, folder: modelFolder(p.opts) != ""}
	}
	cfg.SoloApproval, cfg.Changes, cfg.AutoMerge = p.opts.soloApproval, changesFor(p.opts, d, on.records), p.opts.autoMerge
	if runs != nil { // never a typed nil in the interface: a server without the service must say so
		cfg.Ingest = runs
		if dir := modelFolder(p.opts); dir != "" {
			wireItems(&cfg, dir, d, on.follow, sources)
		}
	}
	on.offerControl(&cfg, kit, p.opts.audit)
	on.queries.offer(&cfg)
	on.graphs.offer(&cfg, p.opts.mcp.limits, d.clock) // the same: a store that keeps no graph stores must say so
	if accept := acceptFor(on, d); accept != nil {    // the same: a store without the record of definitions must say so (ADR-0164)
		cfg.Accept = accept
	}
	return httpapi.New(cfg)
}
