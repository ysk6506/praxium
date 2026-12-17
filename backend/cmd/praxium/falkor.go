package main

import (
	"context"
	"flag"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
)

// The copy of the KGs into FalkorDB (ADR-0172). The flags are the same for `api serve` (which copies after each run it drives, with
// -source-ingestion), `ingest run` (after each run of the command) and `kg export falkordb` (the whole KG again, on request).

// defaultGraphName is the name of the graph of a KG: {kg} is the name of the KG.
const defaultGraphName = "praxium_{kg}"

type falkorOptions struct {
	addr, passwordFile, user, caFile, graph string
	maxSensitivity                          string
	tls                                     bool
}

func addFalkorFlags(fs *flag.FlagSet, o *falkorOptions) {
	fs.StringVar(&o.addr, "falkordb-addr", "", "copy each KG into FalkorDB at host:port after every run (empty: no copy); api serve uses it for the KGs with no graph store of their own")
	addFalkorConnectionFlags(fs, o)
	fs.StringVar(&o.graph, "falkordb-graph", defaultGraphName, "-falkordb-addr: the name of the graph of a KG; {kg} is the name of the KG")
	fs.StringVar(&o.maxSensitivity, "falkordb-max-sensitivity", "open", "-falkordb-addr: the highest sensitivity of a property that is copied (open, restricted or confidential); the graph has no access control of the KG's. Changing it needs the graphs loaded again (kg export falkordb)")
}

// addFalkorConnectionFlags are the flags that say how to log in; the password is only ever a file.
func addFalkorConnectionFlags(fs *flag.FlagSet, o *falkorOptions) {
	fs.StringVar(&o.passwordFile, "falkordb-password-file", "", "-falkordb-addr: the file with the password of FalkorDB (the password is never printed or logged)")
	fs.StringVar(&o.user, "falkordb-user", "", "-falkordb-addr: the user of FalkorDB (Redis ACL); empty logs in with the password alone")
	fs.BoolVar(&o.tls, "falkordb-tls", false, "-falkordb-addr: speak TLS to FalkorDB; the certificate is always checked")
	fs.StringVar(&o.caFile, "falkordb-ca-file", "", "-falkordb-tls: the PEM file of the certificate authority FalkorDB's certificate is checked against (default: the system's)")
}

func (o falkorOptions) enabled() bool { return o.addr != "" }

// config reads the files of the options into the settings of the connection.
func (o falkorOptions) config(d wiring) (falkorsink.Config, error) {
	cfg := falkorsink.Config{Addr: o.addr, User: o.user, TLS: o.tls}
	if o.passwordFile != "" {
		raw, err := d.env.ReadFile(o.passwordFile)
		if err != nil {
			return cfg, kernel.Wrap(falkorsink.CodeConfig, err, "cannot read the password file of FalkorDB")
		}
		cfg.Password = strings.TrimRight(string(raw), "\r\n")
	}
	if o.caFile != "" {
		raw, err := d.env.ReadFile(o.caFile)
		if err != nil {
			return cfg, kernel.Wrap(falkorsink.CodeConfig, err, "cannot read the certificate authority file of FalkorDB")
		}
		cfg.CAPEM = raw
	}
	if !o.tls && o.caFile != "" {
		return cfg, kernel.Errorf(falkorsink.CodeConfig, "-falkordb-ca-file needs -falkordb-tls")
	}
	return cfg, cfg.Check()
}

// graphNameOf is the name of the graph of a KG by the template, which has to hold {kg}: a template without it would put every KG in one graph.
func graphNameOf(template, kg string) (string, error) {
	if template == "" {
		template = defaultGraphName
	}
	if !strings.Contains(template, "{kg}") {
		return "", kernel.Errorf(falkorsink.CodeConfig, "the name of the graph %q has no {kg}: every KG would go into one graph", template)
	}
	name := strings.ReplaceAll(template, "{kg}", kg)
	if len(name) > 128 || strings.ContainsAny(name, "\r\n\x00 ") {
		return "", kernel.Errorf(falkorsink.CodeConfig, "the name of the graph %q is too long or holds a space or a line break", name)
	}
	return name, nil
}

// The two ways a KG gets its place in FalkorDB: the KG is bound to a graph store a person registered (the REST routes of the graph stores),
// or the server's own flags say where every KG goes (the default). A binding wins; with none the flags apply; with neither there is no copy.
const (
	viaGraphStore    = "graph_store"
	viaServerDefault = "server_default"
)

// falkorDefault is where the flags put every KG.
type falkorDefault struct {
	cfg      falkorsink.Config
	template string
	max      model.Sensitivity
}

// falkorPlace is where the copy of one KG goes: the graph store (or the flags), the graph, and the key of its cursor.
type falkorPlace struct {
	via   string
	store graph.GraphStore // set for a bound KG
	addr  string
	graph string
	key   string
	// max is the highest sensitivity of a property that is copied there.
	max model.Sensitivity
}

// falkorCopy copies KGs into FalkorDB and keeps what it said of each run, for the report of the command line.
type falkorCopy struct {
	def    *falkorDefault
	stores graph.GraphStoreKeeper
	// login gives the user and the password of a graph store that names a secret; nil for a copy that has no secret store (the command line).
	login  func(ctx context.Context, st graph.GraphStore) (user, password string, err error)
	src    falkorsink.Source
	kgs    graph.Catalog
	keeper graph.ExportKeeper
	// warns keeps a warning with a run (the record of the runs); nil keeps none.
	warns ingest.RunWarningKeeper
	reg   func() *model.Registry
	clock kernel.Clock
	log   *slog.Logger
	// base is the context a rebuild in the background lives in; it ends with the server.
	base context.Context
	wg   sync.WaitGroup

	mu      sync.Mutex
	last    map[int64]graph.ExportState
	locks   map[graph.KGID]*sync.Mutex
	running map[graph.KGID]bool
	// redo says a whole copy was asked for while one ran: that one began with the set of before, so another follows it (ADR-0217).
	redo map[graph.KGID]bool
	// stale is the KGs whose graph holds another set of properties than the one that is copied now; a read of the graph is refused until it is made again.
	stale map[graph.KGID]bool
	// causes is the cause of the last try of each KG that failed, kept in this process until a try goes through (ADR-0238).
	causes map[graph.KGID]string
	// kicked is when a read last started the copy of a KG again, so that a read that finds a stale graph does not start one at every call.
	kicked map[graph.KGID]time.Time
}

// copyKeeper is the record the copy keeps its state in and tells the runs of what went wrong by (the record of the runs).
type copyKeeper interface {
	graph.ExportKeeper
	ingest.RunWarningKeeper
}

func newFalkorCopy(o falkorOptions, d wiring, store interface {
	graph.Catalog
	falkorsink.Source
}, keeper copyKeeper, reg func() *model.Registry, log *slog.Logger) (*falkorCopy, error) {
	c := &falkorCopy{src: store, kgs: store, keeper: keeper, warns: keeper, reg: reg, clock: d.clock, log: log, base: context.Background(),
		last: map[int64]graph.ExportState{}, locks: map[graph.KGID]*sync.Mutex{}, running: map[graph.KGID]bool{}, redo: map[graph.KGID]bool{},
		stale: map[graph.KGID]bool{}, kicked: map[graph.KGID]time.Time{}}
	if !o.enabled() {
		return c, nil
	}
	cfg, err := o.config(d)
	if err != nil {
		return nil, err
	}
	if _, err := graphNameOf(o.graph, "main"); err != nil {
		return nil, err
	}
	level := model.Sensitivity(o.maxSensitivity)
	if o.maxSensitivity == "" {
		level = model.SensitivityOpen
	}
	if !level.Valid() {
		return nil, kernel.Errorf(falkorsink.CodeConfig, "-falkordb-max-sensitivity %q is not open, restricted or confidential", o.maxSensitivity)
	}
	c.def = &falkorDefault{cfg: cfg, template: o.graph, max: level}
	return c, nil
}

// boundGraphName is the name of the graph of a KG that is bound to a graph store: the name the binding gives (empty: the default), with {kg}
// the name of the KG. A fixed name is allowed here, since a person put it on one KG on purpose.
func boundGraphName(name, kg string) (string, error) {
	if name == "" {
		name = defaultGraphName
	}
	name = strings.ReplaceAll(name, "{kg}", kg)
	if name == "" || len(name) > 128 || strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", kernel.Errorf(falkorsink.CodeConfig, "the name of the graph %q is empty, too long or holds a space or a control character", name)
	}
	return name, nil
}

// place says where the copy of a KG goes, without opening a secret: a binding, else the flags, else nowhere (false).
func (c *falkorCopy) place(ctx context.Context, kg graph.KG) (falkorPlace, bool, error) {
	if c.stores != nil {
		b, found, err := c.stores.KGGraphStore(ctx, kg.ID)
		if err != nil {
			return falkorPlace{}, false, err
		}
		if found {
			st, ok, err := c.stores.GraphStore(ctx, b.Store)
			if err != nil {
				return falkorPlace{}, false, err
			}
			if !ok {
				return falkorPlace{}, false, kernel.Errorf(falkorsink.CodeConfig, "the graph store %q of the KG is gone", b.Store)
			}
			name, err := boundGraphName(b.Graph, kg.Name)
			return falkorPlace{via: viaGraphStore, store: st, addr: st.Addr, graph: name, key: placeKey(st.Addr, name), max: storeLevel(st)}, true, err
		}
	}
	if c.def == nil {
		return falkorPlace{}, false, nil
	}
	name, err := graphNameOf(c.def.template, kg.Name)
	return falkorPlace{via: viaServerDefault, addr: c.def.cfg.Addr, graph: name, key: placeKey(c.def.cfg.Addr, name), max: c.def.max}, true, err
}

func placeKey(addr, graphName string) string { return "falkordb:" + addr + "/" + graphName }

// connection is the settings of the connection of a place: the flags', or the graph store's with the login of its secret.
func (c *falkorCopy) connection(ctx context.Context, p falkorPlace) (falkorsink.Config, error) {
	if p.via != viaGraphStore {
		return c.def.cfg, nil
	}
	cfg := falkorsink.Config{Addr: p.store.Addr, User: p.store.User, TLS: p.store.TLS}
	if p.store.CAPEM != "" {
		cfg.CAPEM = []byte(p.store.CAPEM)
	}
	if p.store.PasswordSecret != "" {
		if c.login == nil {
			return cfg, kernel.Errorf(falkorsink.CodeConfig, "the graph store %q has a password in a secret, which this command cannot open: the server does", p.store.ID)
		}
		user, password, err := c.login(ctx, p.store)
		if err != nil {
			return cfg, err
		}
		if cfg.User == "" {
			cfg.User = user
		}
		cfg.Password = password
	}
	return cfg, cfg.Check()
}

// lock takes the copy of one KG: two copies of a KG never run together, so a rebuild and the copy after a run take turns.
func (c *falkorCopy) lock(kg graph.KGID) func() {
	c.mu.Lock()
	l := c.locks[kg]
	if l == nil {
		l = &sync.Mutex{}
		c.locks[kg] = l
	}
	c.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// sync brings the graph of a KG to it, whole when full. The answer is false when the KG is copied nowhere. A failure that comes before the
// first query (a secret that cannot be opened, a name that cannot be used) is kept in the state of the KG like any other, with the cursor as it was.
func (c *falkorCopy) sync(ctx context.Context, kg graph.KG, full bool) (graph.ExportState, bool, error) {
	out, ok, err := c.syncNow(ctx, kg, full)
	if ok {
		c.setCause(kg.ID, err)
	}
	return out, ok, err
}

func (c *falkorCopy) syncNow(ctx context.Context, kg graph.KG, full bool) (graph.ExportState, bool, error) {
	p, ok, err := c.place(ctx, kg)
	if !ok && err != nil {
		return graph.ExportState{}, false, err
	}
	if !ok {
		return graph.ExportState{}, false, nil
	}
	defer c.lock(kg.ID)()
	var cfg falkorsink.Config
	if err == nil {
		cfg, err = c.connection(ctx, p)
	}
	if err != nil {
		return c.keepFailure(ctx, kg, p, err), true, err
	}
	ex := &falkorsink.Exporter{Source: c.src, Cursors: c.keeper, Registry: c.reg, Target: "falkordb:" + p.addr, Clock: c.clock, MaxSensitivity: p.max,
		Dial: func(ctx context.Context) (falkorsink.Runner, error) { return falkorsink.Dial(ctx, cfg) }}
	out, err := ex.Sync(ctx, kg, p.graph, full)
	if err == nil {
		c.setStale(kg.ID, false)
	}
	return out, true, err
}

// keepFailure keeps that a try failed before it began, with the cursor of the last copy as it was.
func (c *falkorCopy) keepFailure(ctx context.Context, kg graph.KG, p falkorPlace, cause error) graph.ExportState {
	st, _, _ := c.keeper.ExportState(ctx, kg.ID, p.key)
	st.OK, st.Code, st.Graph, st.At = false, string(kernel.CodeOf(cause)), p.graph, c.clock.Now().UTC()
	if err := c.keeper.KeepExport(ctx, kg.ID, p.key, st); err != nil && c.log != nil {
		c.log.Warn("praxium could not keep that the copy of a KG into FalkorDB failed", slog.String("kg", kg.ID.String()), slog.String("code", string(kernel.CodeOf(err))), slog.String("cause", ingest.CauseText(err)))
	}
	return st
}

// export brings the graph of a KG (by id or name) to it, whole when full; a KG that is copied nowhere is a refusal.
func (c *falkorCopy) export(ctx context.Context, ref string, full bool) (graph.ExportState, error) {
	kg, err := c.kgs.GetKG(ctx, ref)
	if err != nil {
		return graph.ExportState{}, err
	}
	out, ok, err := c.sync(ctx, kg, full)
	if !ok && err == nil {
		return out, kernel.Errorf(falkorsink.CodeConfig, "the KG %s is copied nowhere: bind it to a graph store or give -falkordb-addr", kg.Name)
	}
	return out, err
}

// ended is what follows a run (ingestsvc.Config.Ended): after a run that succeeded the graph is brought to the KG. A failure is told in the
// log and kept for the report; it never changes how the run ended.
func (c *falkorCopy) ended(ctx context.Context, no int64, kg graph.KGID, res ingest.FlowResult) {
	if res.End.Stage != ingest.RunSucceeded {
		return
	}
	row, err := c.kgs.GetKG(ctx, kg.String())
	var out graph.ExportState
	ok := false
	if err == nil {
		out, ok, err = c.sync(ctx, row, false)
	}
	if err != nil && c.log != nil {
		c.log.Warn("praxium could not copy the KG into FalkorDB; the next run catches the graph up", slog.String("kg", kg.String()), slog.String("code", string(kernel.CodeOf(err))), slog.String("cause", ingest.CauseText(err)))
	}
	if !ok {
		return
	}
	c.remember(no, out)
	if !out.OK {
		c.warn(ctx, no, out.Code, err)
	}
}

// warn keeps a copy that failed as a warning of the run, in the record of the run (ADR-0250), so that every reader of the run tells it, also after the server is
// started again. It is written at once, in a transaction of its own, after the copy told how it went; a record that cannot be written is told in the log, and
// the run stays as it ended.
func (c *falkorCopy) warn(ctx context.Context, no int64, code string, cause error) {
	if c.warns == nil {
		return
	}
	w := ingest.RunWarning{Code: ingest.WarnGraphCopy, CauseCode: code, Cause: ingest.CauseText(cause)}
	if err := c.warns.AddRunWarning(context.WithoutCancel(ctx), no, w); err != nil && c.log != nil {
		c.log.Warn("praxium could not keep the warning of the copy with the run", slog.Int64("run", no), slog.String("code", string(kernel.CodeOf(err))))
	}
}

// maxOutcomes is how many outcomes of runs the copy keeps for a report that asks for them: the command line takes its own at once, and a server that
// nobody asks keeps the newest of them, not one for every run it ever made.
const maxOutcomes = 64

// remember keeps what the copy said of a run, and forgets the outcomes of the oldest runs past maxOutcomes.
func (c *falkorCopy) remember(no int64, out graph.ExportState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last[no] = out
	for len(c.last) > maxOutcomes {
		oldest := no
		for n := range c.last {
			oldest = min(oldest, n)
		}
		delete(c.last, oldest)
	}
}

// outcomeOf is what was said of a run, or nil when nothing was (and for a command that copies nowhere).
func (c *falkorCopy) outcomeOf(no int64) *graph.ExportState {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	o, ok := c.last[no]
	delete(c.last, no)
	if !ok {
		return nil
	}
	return &o
}

// falkorHook makes the copy of the flags of the command and gives the hook that runs after a run; none when the flags name no FalkorDB.
func (r *cliRun) falkorHook(kgs ingestsvc.KGs, runs *pgingest.Store, log *slog.Logger) (func(context.Context, int64, graph.KGID, ingest.FlowResult), error) {
	if !r.f.falkor.enabled() {
		return nil, nil
	}
	cp, err := newFalkorCopy(r.f.falkor, r.w, kgs, runs, func() *model.Registry { return r.srcs.reg }, log)
	if err != nil {
		return nil, err
	}
	r.falkor = cp
	return cp.ended, nil
}
