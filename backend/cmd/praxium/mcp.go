package main

import (
	"flag"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/devauth"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/mcpapi"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/query"
	"log/slog"
)

// mcpOptions are the flags of the MCP interface (ADR-0062, ADR-0068): whether it is on, and which browser origins may
// call it. The interface is read-only and answers at POST /mcp of the same server and port.
type mcpOptions struct {
	// on is the value of -mcp; set says whether the flag was given. Not given, the mode decides: production is off,
	// the development modes (api serve -mode development, local) are on.
	on, set bool
	// limits are the limits of an account (-mcp-concurrent, -mcp-calls-per-minute, -mcp-objects-per-hour); a zero is no limit.
	limits kgread.LimitSettings
	// origins is the comma-separated list of -mcp-allowed-origins.
	origins string
	// maxSensitivity is -mcp-max-sensitivity: the highest grade the interface lets out whatever the grants of an account say (REQ-502); empty means open.
	maxSensitivity string
}

// grantCap is the cap of the grade of the interface.
func (o mcpOptions) grantCap() access.Grade {
	if g := access.Grade(strings.ToLower(strings.TrimSpace(o.maxSensitivity))); g.Valid() {
		return g
	}
	return access.GradeOpen
}

// addMCPFlags puts the flags on a command. defaultOn is the default of -mcp for the command; api serve decides by
// mode instead (see mcpOptions.set), so it shows the production default.
func addMCPFlags(fs *flag.FlagSet, o *mcpOptions, defaultOn bool) {
	fs.BoolVar(&o.on, "mcp", defaultOn, "serve the read-only MCP interface at POST /mcp (default: on in local and -mode development, off in production)")
	fs.IntVar(&o.limits.Concurrent, "mcp-concurrent", kgread.DefaultLimitSettings.Concurrent, "how many calls of one account /mcp runs at the same time; more are refused at once (0: no limit)")
	fs.IntVar(&o.limits.PerMinute, "mcp-calls-per-minute", kgread.DefaultLimitSettings.PerMinute, "how many calls of one account /mcp takes in a minute (0: no limit)")
	fs.IntVar(&o.limits.ObjectsPerHour, "mcp-objects-per-hour", kgread.DefaultLimitSettings.ObjectsPerHour, "how many objects one account may read through /mcp in an hour (0: no limit)")
	fs.StringVar(&o.maxSensitivity, "mcp-max-sensitivity", "open", "the highest grade of data /mcp lets out whatever the grants of an account say: open, restricted or confidential; "+
		"an attribute above it is masked and a query runs at most at it")
	fs.StringVar(&o.origins, "mcp-allowed-origins", "", "origins of browsers that may call /mcp, comma separated, such as https://console.example (default: none)")
}

// noteMCPFlags remembers which of the flags were given on the command line.
func noteMCPFlags(fs *flag.FlagSet, o *mcpOptions) {
	fs.Visit(func(f *flag.Flag) { o.set = o.set || f.Name == "mcp" })
}

// enabledFor says whether the interface is on for a server in the mode.
func (o mcpOptions) enabledFor(mode string) bool {
	if o.set {
		return o.on
	}
	return strings.ToLower(strings.TrimSpace(mode)) != devauth.ModeProduction
}

// allowedOrigins reads the list of origins and says what is wrong with an entry that is not an origin.
func (o mcpOptions) allowedOrigins() ([]string, error) {
	var out []string
	for _, entry := range strings.Split(o.origins, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		u, err := url.Parse(entry)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "-mcp-allowed-origins wants origins such as https://console.example (a scheme, a host and no path), got %q", entry)
		}
		out = append(out, entry)
	}
	return out, nil
}

// mcpMounts builds the handler of /mcp for a server and says where to mount it. The interface is built even when it is
// off, so /mcp and /.well-known/ answer a JSON 404 and never the page of the web UI. info gives what the server tells of itself at a
// call, with the model it holds then (ADR-0152); src.info nil tells of reg.
func mcpMounts(p serverPlan, kit authKit, d wiring, log *slog.Logger, reg *model.Registry, src mcpSource) ([]httpapi.Mount, error) {
	origins, err := p.opts.mcp.allowedOrigins()
	if err != nil {
		return nil, err
	}
	production := strings.ToLower(strings.TrimSpace(p.opts.mode)) == devauth.ModeProduction
	limits := src.limits
	if limits == nil {
		limits = kgread.NewAccountLimits(p.opts.mcp.limits, d.clock)
	}
	h, err := mcpapi.New(mcpapi.Config{
		Enabled:             p.opts.mcp.enabledFor(p.opts.mode),
		Gate:                kgread.Gate{Authn: kit.authn, Authz: access.RoleTable{}, Limiter: kit.limiter, Log: log},
		ServiceAccountsOnly: production,
		AllowedOrigins:      origins,
		// The Host is checked only on a loopback address with no proxy declared: behind a proxy the Host is the outer name
		// (ADR-0068), and the Origin check and the token stay.
		CheckHost:  isLoopbackAddr(p.opts.addr) && !p.opts.behindProxy,
		TrustProxy: p.opts.behindProxy,
		Info:       mcpapi.Info{Name: "praxium", Version: version, ModelVersion: strconv.Itoa(reg.ModelVersion()), ModelHash: reg.Hash().String()},
		InfoNow:    src.info,
		Directory:  kit.dir,
		ReadsNow:   src.reads, Queries: src.queries, Cypher: src.cypher, Audit: kit.audit,
		Limits: limits,
		Clock:  d.clock, IDs: d.ids, Log: log,
	})
	if err != nil {
		return nil, err
	}
	return []httpapi.Mount{{Match: h.Match, Handler: h}}, nil
}

// mcpSource is what the tools read from: the use case of the KG as the server holds it now, and the port of the saved queries, which a server started
// without -queries does not have (the tools of them then say so).
type mcpSource struct {
	// limits is the count of what an account reads, which the REST routes of the KG count into as well; nil makes one for the interface alone.
	limits  *kgread.AccountLimits
	reads   func() *kgread.Service
	queries mcpapi.Queries
	// cypher is the port of kg_cypher over the copy of the KGs in FalkorDB (ADR-0207); nil for a server that keeps no graph stores.
	cypher kgread.CypherReader
	// info is what the server tells of itself at a call; nil tells of the model the server started with.
	info func() mcpapi.Info
}

// mcpGate is what judges a call of the MCP interface: the log, the grants of the accounts, the clock they are judged by and the cap of the grade
// (ADR-0194), and the observability whose health the answers hint at (nil without one, ADR-0203).
type mcpGate struct {
	log     *slog.Logger
	grants  access.GrantBook
	now     func() time.Time
	cap     access.Grade
	observe *observe.Service
	// duplicates keeps the candidates for duplicates (nil without PostgreSQL, ADR-0242).
	duplicates kgread.DuplicateBook
}

// mcpSourceOf builds the source over the engine of the queries, the store and the desk of the queries (nil without -queries). held gives the model the
// server holds at a call; nil means reg.
func mcpSourceOf(engine *query.Engine, store graph.Store, reg *model.Registry, held func() *model.Registry, desk *queryDesk, gate mcpGate) mcpSource {
	src := mcpSource{reads: func() *kgread.Service {
		r := reg
		if held != nil {
			r = held()
		}
		svc := &kgread.Service{Registry: r, Queries: engine.With(r), KGs: store, Log: gate.log, Grants: gate.grants, Now: gate.now, Cap: gate.cap, Observe: gate.observe, Duplicates: gate.duplicates}
		if desk != nil {
			svc.Reads = desk.reads.With(r)
		}
		return svc
	}}
	if desk != nil {
		src.queries = &mcpDesk{q: desk, log: gate.log, reads: src.reads}
	}
	return src
}
