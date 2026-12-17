package httpapi

import (
	"context"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// Defaults of the server's limits.
const (
	// DefaultMaxBodyBytes is the body size limit when the configuration gives none.
	DefaultMaxBodyBytes int64 = 1 << 20
	// DefaultGrace is how long a shutdown waits for requests in flight.
	DefaultGrace = 15 * time.Second
)

// Config is everything a Server needs from the outside. The composition root
// builds it; the tests pass fixed parts.
type Config struct {
	// Registry is the type registry the model routes read.
	Registry *model.Registry
	// Model gives the registry the server holds now (ADR-0152): a request takes it once when it starts, and the model routes, the read
	// filter and the queries of that request use it to its end. Nil means Registry, which does not change.
	Model func() *model.Registry
	// Authenticator turns a bearer token into a subject. Nil means no one can
	// authenticate: only the routes open to everyone answer.
	Authenticator access.Authenticator
	// Directory is the management of users, service accounts and tokens (ADR-0044). Nil means the server has none (the
	// development authenticator): the management routes answer server.feature_disabled.
	Directory access.Directory
	// Limiter slows down a caller that keeps presenting refused tokens; nil means no limit.
	Limiter access.FailureLimiter
	// TrustProxy says that a reverse proxy in front appends the caller's address to X-Forwarded-For, so the limiter
	// counts that address and not the proxy's.
	TrustProxy bool
	// Authorizer judges abilities; nil means the role table, with the scope of the grants when Grants is set.
	Authorizer access.Authorizer
	// Grants is the management and the reading of the grants (ADR-0194). Nil means the server has none (the development authenticator): the routes of the
	// grants answer server.feature_disabled, and every role holds the whole scope at open as it always did.
	Grants access.GrantStore
	// Audit is the audit record (ADR-0194). Nil means the server keeps none: the routes answer not_found and the log lines are all there is.
	Audit access.AuditLog
	// QuerySwitches turns queries off and on (REQ-586). Nil means the server was not started with -queries.
	QuerySwitches QuerySwitches
	// SourceHolds keeps the sources that a leaked secret put on hold (REQ-217). Nil means the server keeps none.
	SourceHolds SourceHolds
	// SecretRotationDays is the age after which the version of a secret in use is overdue; zero means the server does not watch it (REQ-213).
	SecretRotationDays int
	// Clock times the access log; IDs issue trace ids.
	Clock kernel.Clock
	IDs   kernel.IDGenerator
	// Logger receives the access log and the server's own messages.
	Logger *slog.Logger
	// MaxBodyBytes limits a request body; zero means DefaultMaxBodyBytes.
	MaxBodyBytes int64
	// TotalCap is how many matches a list counts exactly (the setting total_cap); zero is query.DefaultTotalCap (ADR-0241).
	TotalCap int
	// Grace is the shutdown wait; zero means DefaultGrace.
	Grace time.Duration
	// KGs says which KGs there are; nil means the server has no store and the KG routes answer 503.
	KGs KGSource
	// Observe is the observability of the product: the health, the quality, the objectives and the hint on the answers (ADR-0203). Nil means the server judges
	// none: its routes answer server.unavailable and no answer carries a hint.
	Observe *observe.Service
	// Alerts are the alerts of the product (ADR-0216). Nil means the server makes none: its routes answer server.unavailable.
	Alerts *alert.Service
	// Duplicates keeps the candidates for duplicates of the scan (ADR-0242). Nil means the server keeps none: its routes answer server.unavailable.
	Duplicates kgread.DuplicateBook
	// Reads makes the built-in reads (find, get, neighbors, the reachable set) over the query schema of a KG through the executor of the queries
	// (ADR-0198). Nil means the server does not answer them: it was not started with -queries on PostgreSQL, and the routes answer server.unavailable.
	Reads kgread.Reader
	// Queries serves the difference of two versions and the list of the versions from the snapshots of the store (ADR-0182); nil gives those routes 503.
	Queries *query.Engine
	// Ingest is the service of the runs of the sources (ADR-0134, ADR-0135). Nil means the server was not started with
	// -source-ingestion: the routes of the sources and of the runs answer server.feature_disabled.
	Ingest IngestService
	// Accept takes a KG back to the definitions the server holds (POST /v1/kgs/{kg}/definitions:accept, ADR-0164). Nil means the store keeps
	// no record of the definitions of its KGs (memory, file): the route answers conflict.state_not_allowed.
	Accept KGAcceptance
	// GraphStores is the service of the graph stores and of the copy of the KGs into them (ADR-0173). Nil means the store of the server keeps
	// none (memory, file): the routes answer conflict.state_not_allowed.
	GraphStores GraphStoreService
	// KGAdmin is the life of a KG: making one, its deletion and the move to the hash key of the installation (ADR-0254). Nil means the store keeps none (memory, file).
	KGAdmin KGAdmin
	// Uploads puts a file into the input folder of the file sources (POST /v1/sources/{source_id}/uploads, ADR-0254). Nil means the server has no input folder: the route answers server.feature_disabled.
	Uploads SourceUploads
	// SavedQueries is the service of the queries that people write: the free-form query and the saved queries (ADR-0186). Nil means the server was
	// not started with -queries: the routes answer server.unavailable.
	SavedQueries QueryService
	// GraphQuery runs a Cypher query on the copy of a KG in FalkorDB (ADR-0207). Nil means the server keeps no copy to ask (it was not started
	// with -store postgres): the route answers server.unavailable.
	GraphQuery kgread.CypherReader
	// QueryGrade is the sensitivity grade a caller's queries run in (the role of the grade, query-execution.md 2). Nil gives every caller the
	// default grant: open.
	QueryGrade func(access.Subject) model.Sensitivity
	// Definitions is the following of the definitions the server holds (ADR-0162): the reload and the status, and what the readiness
	// probe says of it. Nil means a server put together without one, which holds its model as the set 0.
	Definitions DefinitionsService
	// DefinitionItems is the service of the definition items of the kinds source and mapping: the list, the check, the preview and the
	// direct apply (REQ-496). Nil means the server was not started with -source-ingestion: the routes answer server.feature_disabled.
	DefinitionItems DefinitionItems
	// DefinitionKinds gives the kinds of definition that are not sources or mappings (objectives, alert rules, edge definitions, type overlays): the check of a
	// document, the change it makes and the catalogs a document chooses its values from (ADR-0222). Nil means the server has none: the routes answer
	// server.feature_disabled (the catalogs, not found).
	DefinitionKinds DefinitionKinds
	// SourceOps reaches the sources for a person: the check and the introspection of a source (REQ-491). Nil means the server was not
	// started with -source-ingestion: the routes answer server.feature_disabled.
	SourceOps SourceOps
	// TrialIngests runs the trial ingests (ADR-0245). Nil means the server was not started with -source-ingestion: the routes answer server.feature_disabled.
	TrialIngests TrialIngests
	// Secrets is the administration of the secrets of the sources (REQ-475). Nil means the server was not started with -source-ingestion.
	Secrets SecretAdmin
	// Changes is what the routes that change the definitions need (ADR-0175). Nil means the server serves none: they answer server.unavailable.
	Changes DefinitionChangesSource
	// SoloApproval is the public setting solo_approval (REQ-236): an author may approve their own proposal. Off by default; when on, every
	// such approval is marked in the audit and the readiness probe warns.
	SoloApproval bool
	// AutoMerge makes the server merge the approved proposals of the merge queue itself, in the order of the queue, each one that is ready (REQ-221, ADR-0195). Off by
	// default: a person merges.
	AutoMerge bool
	// Info gives the version numbers of the build and of the database for GET /v1/server-info (ADR-0214). Nil gives the version alone.
	Info ServerInfo
	// Events is the log of events the routes of events read (ADR-0184). Nil means the server was not started with -source-ingestion, which is what appends to the log: the routes of events answer server.feature_disabled.
	Events *events.Log
	// EventsFed says that something of this server appends to Events: the service of the runs of the sources (-source-ingestion). A server where
	// it is false answers GET /v1/events with an empty list and says in its meta that no event is made here (ADR-0212).
	EventsFed bool
	// EventConnections is how many streams of events one account may keep open (zero is DefaultEventConnections); EventHeartbeat and
	// EventRecheck are how often a stream sends a line to keep alive and asks again if its account is still good (zero is the default).
	EventConnections int
	EventHeartbeat   time.Duration
	EventRecheck     time.Duration
	// Limits are the limits of the calls of one account (zero is the defaults).
	Limits Limits
	// ReadLimits is the count of the objects an account reads in an hour (REQ-519), which the MCP interface and the reads of REST share (ADR-0213). Nil
	// counts none.
	ReadLimits *kgread.AccountLimits
	// UI is the built web UI, served at / next to the API. Nil means the server serves the API only (ADR-0035).
	UI fs.FS
	// Version is the build version, reported by capabilities later and logged now.
	Version string
	// CORS lets the pages of the listed origins call the API from the browser (ADR-0221). The zero value is off.
	CORS CORS
	// OIDC says that the server takes the access tokens of an OpenID Connect provider (ADR-0221); GET /v1/capabilities tells it.
	OIDC bool
	// EventSettings are the settings of the events the composition root made (how often a run tells its progress, when the metrics tell that they moved),
	// which GET /v1/capabilities tells (ADR-0224).
	EventSettings EventSettings
	// Mounts are handlers of other adapters that the composition root puts in front of the routes and the web UI, for
	// the addresses they say they own (the MCP interface: /mcp and /.well-known/, ADR-0062). They sit inside the trace,
	// the access log and the recovery, and outside the body check of this server, which has its own order of checks.
	Mounts []Mount
}

// Mount is an address space handed to another handler: Match says which paths are its own.
type Mount struct {
	Match   func(path string) bool
	Handler http.Handler
}

// Server serves the contract. Build it with New; it is safe for concurrent use.
type Server struct {
	model        func() *model.Registry
	views        atomic.Pointer[modelView]
	queries      *query.Engine
	reads        kgread.Reader
	observe      *observe.Service
	alerts       *alert.Service
	duplicates   kgread.DuplicateBook
	authz        access.Authorizer
	grants       access.GrantStore
	audits       access.AuditLog
	switches     QuerySwitches
	holds        SourceHolds
	rotationDays int
	dir          access.Directory
	idem         *idemCache
	trustProxy   bool
	clock        kernel.Clock
	ids          kernel.IDGenerator
	log          *slog.Logger
	maxBody      int64
	totalCap     int
	grace        time.Duration
	version      string
	mounts       []Mount
	cors         *corsPolicy
	mux          *http.ServeMux
	handler      http.Handler
	gate         kgread.Gate
	kgs          KGSource
	ingest       IngestService
	accept       KGAcceptance
	graphs       GraphStoreService
	kgAdmin      KGAdmin
	uploads      SourceUploads
	qsvc         QueryService
	cypher       kgread.CypherReader
	queryGrade   func(access.Subject) model.Sensitivity
	defs         DefinitionsService
	changes      DefinitionChangesSource
	items        DefinitionItems
	defKinds     DefinitionKinds
	sourceOps    SourceOps
	trials       TrialIngests
	secrets      SecretAdmin
	samples      *sampleStore
	streamAudit  streamAudits
	soloApproval bool
	// autoMerge says that the server merges the approved proposals of the queue itself (REQ-221); queueKick asks its loop to look over the queue now.
	autoMerge bool
	queueKick chan struct{}
	// dryCache keeps the dry runs of proposals under their key, and dryBudget counts the dry runs of each principal (REQ-221).
	dryCache      *proposalcheck.Cache
	dryBudget     *proposalcheck.Budget
	events        *events.Log
	info          ServerInfo
	eventsFed     bool
	calls         *callLimits
	readLimits    *kgread.AccountLimits
	streams       eventStreams
	oidc          bool
	eventSettings EventSettings
	eventConns    int
	eventBeat     time.Duration
	eventRecheck  time.Duration
	// drain is closed when the server goes down, so that the streams end before the wait of the shutdown.
	drain     chan struct{}
	drainOnce sync.Once
	ui        fs.FS
	started   atomic.Bool
	draining  atomic.Bool
	ready     readyCache
}

// New builds a server and registers every route of the route table.
func New(cfg Config) (*Server, error) {
	current := cfg.Model
	if current == nil {
		fixed := cfg.Registry
		current = func() *model.Registry { return fixed }
	}
	if current() == nil || cfg.Clock == nil || cfg.IDs == nil || cfg.Logger == nil {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "a server needs a registry, a clock, an id generator and a logger")
	}
	s := &Server{
		model: current, queries: cfg.Queries, reads: cfg.Reads, observe: cfg.Observe, alerts: cfg.Alerts, duplicates: cfg.Duplicates, authz: cfg.Authorizer, clock: cfg.Clock,
		ids: cfg.IDs, log: cfg.Logger, kgs: cfg.KGs, ui: cfg.UI, maxBody: cfg.MaxBodyBytes, totalCap: cfg.TotalCap, grace: cfg.Grace, version: cfg.Version, mounts: cfg.Mounts,
		mux: http.NewServeMux(), dir: cfg.Directory, trustProxy: cfg.TrustProxy, idem: newIdemCache(cfg.Clock), ingest: cfg.Ingest,
		accept: cfg.Accept, info: cfg.Info,
		defs:     cfg.Definitions,
		items:    cfg.DefinitionItems,
		defKinds: cfg.DefinitionKinds,
		graphs:   cfg.GraphStores, kgAdmin: cfg.KGAdmin, uploads: cfg.Uploads, qsvc: cfg.SavedQueries, cypher: cfg.GraphQuery, queryGrade: cfg.QueryGrade, changes: cfg.Changes, soloApproval: cfg.SoloApproval, autoMerge: cfg.AutoMerge, queueKick: make(chan struct{}, 1),
		sourceOps: cfg.SourceOps, trials: cfg.TrialIngests, secrets: cfg.Secrets, samples: newSampleStore(cfg.Clock, cfg.IDs),
		dryCache: proposalcheck.NewCache(0), dryBudget: proposalcheck.NewBudget(0),
	}
	s.grants, s.audits, s.switches, s.holds, s.rotationDays = cfg.Grants, cfg.Audit, cfg.QuerySwitches, cfg.SourceHolds, cfg.SecretRotationDays
	if s.authz == nil {
		s.authz = access.RoleTable{}
		if s.grants != nil {
			s.authz = access.GrantAuthorizer{Base: access.RoleTable{}, Book: s.grants, Now: cfg.Clock.Now}
		}
	}
	s.calls = newCallLimits(cfg.Limits)
	s.readLimits = cfg.ReadLimits
	s.oidc, s.eventSettings = cfg.OIDC, cfg.EventSettings
	if err := s.setEvents(cfg); err != nil {
		return nil, err
	}
	if err := s.setCORS(cfg.CORS); err != nil {
		return nil, err
	}
	s.defaults()
	s.gate = kgread.Gate{Authn: cfg.Authenticator, Authz: s.authz, Limiter: cfg.Limiter, Log: s.log}
	s.view()
	s.register(s.routeSpecs())
	s.handler = s.chain(http.HandlerFunc(s.dispatch))
	return s, nil
}

// modelView is what the routes read of one registry: the registry, the lists of the model routes made from it and the reading of the KGs
// over it (the read filter and the queries). A request takes the view of the registry the server holds when it starts and keeps it to
// its end (ADR-0152), so the parse of a filter and the shape of the answer are of one model, and so are the entity tags and the cursors
// of the model routes, which carry its hash.
type modelView struct {
	reg   *model.Registry
	lists *registryLists
	read  *kgread.Service
}

// view is the view of the registry the server holds now: the kept one when the registry is the same, else one made now and kept. Two
// requests that come when the registry changes may both make one; either is right.
func (s *Server) view() *modelView {
	reg := s.model()
	if v := s.views.Load(); v != nil && v.reg == reg {
		return v
	}
	v := &modelView{reg: reg, lists: buildRegistryLists(reg), read: &kgread.Service{Registry: reg, KGs: s.kgs, Log: s.log, Now: s.clock.Now}}
	if s.grants != nil {
		v.read.Grants = s.grants
	}
	if s.queries != nil {
		v.read.Queries = s.queries.With(reg)
	}
	v.read.Observe = s.observe
	v.read.Duplicates = s.duplicates
	v.read.Alerts = s.alerts
	if s.reads != nil {
		v.read.Reads = s.reads
		if f, ok := s.reads.(kgread.ReaderFor); ok {
			v.read.Reads = f.With(reg)
		}
	}
	s.views.Store(v)
	return v
}

// Handler is the http.Handler of the whole API, middleware included.
func (s *Server) Handler() http.Handler { return s.handler }

// MarkStarted tells the server it is up: /v1/health/started answers 200 from now on.
// Serve does this itself; it is public for servers run through Handler alone.
func (s *Server) MarkStarted() { s.started.Store(true) }

// Serve serves on the listener until ctx ends, then stops taking new
// connections and waits up to the grace period for the requests in flight
// (graceful shutdown). While it waits, /v1/health/ready answers 503.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}
	done := make(chan error, 1)
	// started is set before the first request can be served: a request that waited in the listener's queue (one sent right
	// after the program said it was ready) is answered 200, not "starting".
	s.started.Store(true)
	if s.autoMerge && s.changes != nil {
		go s.runMergeQueue(ctx)
	}
	go s.runStreamAudit(ctx)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	s.draining.Store(true)
	s.drainOnce.Do(func() { close(s.drain) })
	shutdownCtx, cancel := context.WithTimeout(context.Background(), s.grace)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
		return err
	}
	<-done
	s.FlushStreamAudit() // the minute the server was in is written before it goes down
	return nil
}

// wrap turns a route into a handler with the checks every route shares:
// content negotiation, authentication, authorization.
func (s *Server) wrap(spec routeSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := &call{s: s, w: w, r: r, trace: traceOf(r.Context()), m: s.view()}
		if !acceptsMedia(r.Header.Get("Accept"), spec.stream) {
			c.fail("invalid_input.not_acceptable", map[string]any{"accept": r.Header.Get("Accept")})
			return
		}
		if !c.authorize(spec) {
			return
		}
		if spec.needsIdempotencyKey() && !c.requireIdempotencyKey() {
			return
		}
		release, ok := c.limitCalls(spec)
		if !ok {
			return
		}
		defer release()
		defer func() {
			if c.release != nil {
				c.release()
			}
		}()
		spec.handle(c)
	}
}

// dispatch sends a request to its route, or answers 405 or 404 as a problem.
func (s *Server) dispatch(w http.ResponseWriter, r *http.Request) {
	if _, pattern := s.mux.Handler(r); pattern != "" {
		s.mux.ServeHTTP(w, r)
		return
	}
	if s.serveUI(w, r) {
		return
	}
	c := &call{s: s, w: w, r: r, trace: traceOf(r.Context())}
	if allowed := s.allowedMethods(r); len(allowed) > 0 {
		w.Header().Set("Allow", joinMethods(allowed))
		c.fail("invalid_input.method_not_allowed", map[string]any{"method": r.Method, "allowed": allowed})
		return
	}
	c.notFound("route", c.r.URL.Path)
}

// allowedMethods lists the methods the request's path has routes for.
func (s *Server) allowedMethods(r *http.Request) []string {
	var out []string
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		probe := r.Clone(r.Context())
		probe.Method = m
		if _, pattern := s.mux.Handler(probe); pattern != "" {
			out = append(out, m)
		}
	}
	return out
}

func joinMethods(methods []string) string {
	out := ""
	for i, m := range methods {
		if i > 0 {
			out += ", "
		}
		out += m
	}
	return out
}

// register puts the routes on the router. Routes that the router cannot tell apart (several actions `{id}:verb` of one
// resource share one wildcard segment, ADR-0044) share one entry that picks the route by the verb of the segment.
func (s *Server) register(specs []routeSpec) {
	groups := map[string][]routeSpec{}
	var order []string
	for _, spec := range specs {
		key := spec.method + " " + spec.muxPath()
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], spec)
	}
	for _, key := range order {
		group := groups[key]
		if len(group) == 1 {
			s.mux.HandleFunc(key, s.wrap(group[0]))
			continue
		}
		handlers := make([]http.HandlerFunc, len(group))
		for i, spec := range group {
			handlers[i] = s.wrap(spec)
		}
		s.mux.HandleFunc(key, func(w http.ResponseWriter, r *http.Request) {
			for i, spec := range group {
				verb := spec.path[strings.LastIndex(spec.path, ":"):]
				if strings.HasSuffix(r.URL.Path, verb) {
					handlers[i](w, r)
					return
				}
			}
			(&call{s: s, w: w, r: r, trace: traceOf(r.Context())}).notFound("route", r.URL.Path)
		})
	}
}

// setEvents sets the log of events and the limits of the streams from the configuration.
func (s *Server) setEvents(cfg Config) error {
	s.events, s.drain, s.eventsFed = cfg.Events, make(chan struct{}), cfg.EventsFed
	if s.events == nil {
		l, err := events.NewLog(events.Config{Clock: cfg.Clock, Bytes: kernel.SystemBytes{}})
		if err != nil {
			return err
		}
		s.events = l
	}
	s.eventConns, s.eventBeat, s.eventRecheck = cfg.EventConnections, cfg.EventHeartbeat, cfg.EventRecheck
	if s.eventConns <= 0 {
		s.eventConns = DefaultEventConnections
	}
	if s.eventBeat <= 0 {
		s.eventBeat = DefaultEventHeartbeat
	}
	if s.eventRecheck <= 0 {
		s.eventRecheck = DefaultEventRecheck
	}
	return nil
}
