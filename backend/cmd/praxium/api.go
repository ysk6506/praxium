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
	"github.com/ysk6506/praxium/backend/internal/kgread"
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
	// tmpDir is the directory the spools of the derived datasets are made in and that is checked before a run (checkSpoolDir); empty means the temporary directory
	// of the system. The tests give one.
	tmpDir string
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
	// pid gives the number of this process, which the mark of a data folder records (servingmark.go); nil is the system's. The tests that run a server and a
	// command in one process give the command another number, to make the server look like another process's.
	pid func() int
	// pools counts the sets of pools the server opens (dbconns.go); runServer makes it when there is none.
	pools *poolCount
	// rekeyTune cuts the move of a KG to the hash key of the installation into small steps; zero is what a deployment runs. The tests give a small chunk and a function
	// that is told of each chunk written, to stop a move between two chunks.
	rekeyTune rekeyTune
	// wrapKGs gives the store of the KGs the runs of the sources write to in the place of itself; nil is the store. The tests give one that fails the write of a chunk,
	// to see that a run whose apply breaks ends.
	wrapKGs func(ingestsvc.KGs) ingestsvc.KGs
}

// systemWiring is the wiring of the real process.
func systemWiring() wiring {
	return wiring{
		deps: deps{clock: kernel.SystemClock{}, ids: kernel.NewRandomIDs(kernel.NewSystemRng()),
			audit: httpapi.LogDefinitionsAuditor{Logger: slog.New(slog.NewJSONHandler(os.Stderr, nil))}},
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
	if args[1] == "harden" {
		if len(args) > 2 && helpFlagWord(args[2]) {
			return 0, false
		}
		return runHarden(args[2:], stdout, stderr, w), true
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
	// storeTCP are the settings of the sockets to the PostgreSQL of the server: keepalive and TCP_USER_TIMEOUT (0: the default, negative: off, ADR-0247).
	storeTCP tcpSettings
	// dbMaxConns is the budget of connections of a server to its PostgreSQL, all its sets and the lock of the server together (0: DefaultDBConnections).
	dbMaxConns int
	// web is whether the server also serves the embedded web UI at / (ADR-0035).
	web bool
	// tlsCert and tlsKey are the files of the certificate and key the server speaks TLS with; behindProxy says that a
	// reverse proxy in front ends TLS and appends the caller's address to X-Forwarded-For (ADR-0044).
	tlsCert, tlsKey      string
	behindProxy          bool
	allowUnverifiedDBTLS bool // production may use a PostgreSQL link to another machine that does not check the server (ADR-0064)
	// mcp are the flags of the MCP interface (mcp.go).
	mcp mcpOptions
	// oidc and browser are the flags of the sign-in of people through an OpenID Connect provider and of the origins of the web pages that
	// may call the API (oidcwire.go, ADR-0221).
	oidc    oidcOptions
	browser browserOptions
	// events are the settings of how much the events tell of progress and of the metrics that moved (eventflags.go, ADR-0224).
	events eventOptions
	// sources are the flags of the reading of sources (sourceflags.go, ADR-0133).
	sources sourceOptions
	// falkor are the flags of the copy of the KGs into FalkorDB after each run the server drives (falkor.go, ADR-0172).
	falkor falkorOptions
	// queries are the flags of the queries that people write (querydesk.go, ADR-0186).
	queries queriesOptions
	// audit are the flags of the audit record and of the age of secrets (auditwire.go, ADR-0194).
	audit auditOptions
	// history are the flags of the retention of the old history of the KGs (historykeep.go, ADR-0240).
	history historyOptions
	// devFlag is the first development-only flag that was given (without its dash), "" when none was.
	devFlag string
	// modeSet is whether -mode was on the command line: a start with no -mode at all is told how to get going.
	modeSet bool
	// given are the names of the flags on the command line (without their dash).
	given map[string]bool
	// definitionsPoll is how often a PostgreSQL server with a data folder follows the head of the definitions (ADR-0162); 0 only when a
	// reload is asked.
	definitionsPoll time.Duration
	soloApproval    bool // -solo-approval (REQ-236)
	totalCap        int  // -total-cap (ADR-0241); zero is the default
	autoMerge       bool // -auto-merge (REQ-221)
}

// usageProblem is an error of the command line of api serve: the message is followed by the usage line.
type usageProblem struct{ error }

func (e usageProblem) Unwrap() error { return e.error }

func parseServe(args []string) (serveOptions, error) {
	var o serveOptions
	fs := newServeFlags(&o)
	if err := fs.Parse(args); err != nil {
		return o, usageProblem{kernel.Wrap(kernel.CodeInvalidValue, flagProblem(err), "bad flags for api serve")}
	}
	noteMCPFlags(fs, &o.mcp)
	o.given = map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		o.given[f.Name] = true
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
	if err := checkHistoryFlags(o.history); err != nil {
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
	warnIgnored(log, p.opts)
	stopCtx, stop := d.signals()
	defer stop()
	h := &holder{}
	// The store is opened and the lock of the server is taken on it before anything is read or written (ADR-0212).
	stopCtx, store, lockLost, closeStore, err := openHeldStore(stopCtx, p.opts, &d, log, h.models)
	if err != nil {
		return err
	}
	defer closeLogged(closeStore, log)
	// The folder of the definitions is marked as served, so that no command writes it behind the server (ADR-0252).
	mark, err := holdFolderForServer(p.opts, d, log)
	if err != nil {
		return err
	}
	defer mark.release()
	// The definitions are read once the store is open, so the folder of a file store is ours (its lock is held) and no change of
	// the definitions can come between the read and the start. A PostgreSQL server follows the head of its folder when it starts: the KGs
	// are brought to the set it holds before it answers (ADR-0133, ADR-0152), and no command writes the folder while it runs.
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
	if err = lease.takeEarly(p.listenFirst, d, p.opts.addr); err != nil {
		return err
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
	served := servedStore{store: store, reg: reg, log: log, held: h, follow: follow, records: &recordsHolder{}, trials: &trialHolder{}}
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
	defer startHistoryKeep(stopCtx, historyFor(store, p.opts.history, kit.audit, d.clock, log), p.opts.history, log)()
	if tlsCfg != nil {
		lease.ln = tls.NewListener(lease.ln, tlsCfg)
	}
	ln := lease.ln
	log.Info("praxium api listening", slog.String("addr", ln.Addr().String()), slog.String("mode", p.opts.mode),
		slog.Bool("dev_auth", p.authn != nil), slog.String("auth", kit.name), slog.Bool("tls", tlsCfg != nil),
		slog.String("store", p.opts.store), slog.Int("db_pool_sets", d.pools.sets()), slog.Int("db_connections_max", d.pools.maxConnections()), slog.Int("db_connections_budget", d.pools.budget()), slog.String("db_connections_by_part", d.pools.shares()), slog.Bool("mcp", p.opts.mcp.enabledFor(p.opts.mode)), slog.String("web_ui", uiState(p.opts)), slog.String("version", version))
	mark.listening(ln.Addr().String())
	p.announce(ln.Addr(), rep)
	lease.serving = true
	return lockLost(srv.Serve(stopCtx, ln))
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

// newServer wires the API server over the store. runs is the service of the runs of the sources, which the routes of the runs are the
// transport of (ADR-0135), or nil when the server was not started with -source-ingestion: it then has no such service, which the routes
// say by their own problem code.
func newServer(p serverPlan, kit authKit, d wiring, on servedStore, runs *ingestsvc.Service, sources *sourceKit) (*httpapi.Server, error) {
	store, reg, log := on.store, on.reg, on.log
	if kit.audit != nil { // every change and export of the definitions of this server goes into its audit record (ADR-0247)
		d.deps.audit = httpapi.DefinitionsAuditor{Log: kit.audit, Logger: log}
	}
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
	src := mcpSourceOf(queries, store, reg, held, on.queries, mcpGate{log: log, grants: kit.grants, now: d.clock.Now, cap: p.opts.mcp.grantCap(), observe: on.observe.service(), duplicates: on.dups.service()})
	src.info, src.cypher, src.limits = info, on.graphs.reader(), kgread.NewAccountLimits(p.opts.mcp.limits, d.clock) // one count of the objects read, for /mcp and REST (ADR-0213)
	mounts, err := mcpMounts(p, kit, d, log, reg, src)
	if err != nil {
		return nil, err
	}
	cfg := httpapi.Config{
		TotalCap: p.opts.totalCap,
		Mounts:   mounts, ReadLimits: src.limits, Registry: reg, Authenticator: kit.authn, Directory: kit.dir, Limiter: kit.limiter, TrustProxy: p.opts.behindProxy,
		Clock: d.clock, IDs: d.ids, Logger: log, Version: version, Queries: queries, KGs: store, UI: uiFor(p.opts), Events: on.events, EventsFed: runs != nil, Observe: on.observe.service(), Alerts: on.observe.alertDesk().service(), Duplicates: on.dups.service(),
	}
	if on.held != nil {
		cfg.Model = on.held.registry
	}
	if on.follow != nil {
		cfg.Definitions = definitionsDesk{f: on.follow, h: on.held, folder: modelFolder(p.opts) != ""}
	}
	if cfg.CORS, err = p.opts.browser.corsFor(); err != nil {
		return nil, err
	}
	cfg.OIDC, cfg.EventSettings = p.opts.oidc.enabled(), p.opts.events.settings()
	cfg.SoloApproval, cfg.Changes, cfg.AutoMerge = p.opts.soloApproval, changesFor(p.opts, d, on.records, kit.grants, on.dups), p.opts.autoMerge
	kinds := kindsFor(p.opts, d)
	if err := wireIngest(&cfg, p, d, on, runs, sources); err != nil {
		return nil, err
	}
	kinds.items = cfg.DefinitionItems // nil on a server that does not hold the items
	cfg.DefinitionKinds = kinds
	cfg.Info = serverInfoFor(p.opts.store, store).keepingHistory(store, p.opts.history)
	on.offerControl(&cfg, kit, p.opts.audit)
	on.queries.offer(&cfg)
	on.kgAdmin.offer(&cfg)
	on.graphs.offer(&cfg, src.limits)              // the same: a store that keeps no graph stores must say so
	if accept := acceptFor(on, d); accept != nil { // the same: a store without the record of definitions must say so (ADR-0164)
		cfg.Accept = accept
	}
	return httpapi.New(cfg)
}

// wireIngest gives the config the service of the runs and, when the server holds a model folder, the routes of the definition items and
// the entrance of the webhooks received (ADR-0256). A server without the service gives it nothing: it must say so.
func wireIngest(cfg *httpapi.Config, p serverPlan, d wiring, on servedStore, runs *ingestsvc.Service, sources *sourceKit) error {
	if runs == nil { // never a typed nil in the interface
		return nil
	}
	cfg.Ingest = runs
	dir := modelFolder(p.opts)
	if dir == "" {
		return nil
	}
	wireItems(cfg, dir, d, on.follow, sources, on)
	return mountWebhooks(cfg, d, on, runs, sources, p.opts.behindProxy)
}
