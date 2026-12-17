package main

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/access"
	"log/slog"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// The graph stores of a server and the copy of the KGs into them (ADR-0173). The desk is what the routes of the graph stores are the
// transport of: it keeps the stores and the choice of each KG in PostgreSQL (graph.GraphStoreKeeper), tells where a KG is copied and how
// the last copy went, and starts the whole copy again in the background. The copy itself is the falkorCopy of the flags (falkor.go), which
// reads the choice of a KG after every run. The password of a store is never held here: a store names a secret, and the secret store is
// opened for the one connection that needs it, as a run opens it for a source.

// graphTestLimit is how long a test of a connection waits.
const graphTestLimit = 15 * time.Second

type graphDesk struct {
	stores graph.GraphStoreKeeper
	cp     *falkorCopy
	cat    graph.Catalog
	loc    secretLocation
	w      wiring
	clock  kernel.Clock
	ids    kernel.IDGenerator
	// set is the effective hash of the definition set the server holds, which a KG made here is made with.
	set func() kernel.Hash
	log *slog.Logger
	// audit is the durable audit record, where each open of the password of a store is written (ADR-0194 7).
	audit access.AuditLog
	// rec is the record of the runs on the pool of the graph stores, which the desk of the KGs keeps its jobs and requests in (ADR-0254).
	rec *pgingest.Store
}

var _ httpapi.GraphStoreService = (*graphDesk)(nil)

// serveGraphStores makes the desk of a server over a PostgreSQL store; any other store keeps no graph store and gets none. The function it
// gives waits for the copies in the background and then lets go of the pools; it is called after the service of the runs is closed.
func serveGraphStores(ctx context.Context, p serverPlan, d wiring, on servedStore) (*graphDesk, func(), error) {
	if p.opts.store != storePostgres {
		return nil, func() {}, nil
	}
	keeper, closeRuns, err := openIngestStore(ctx, p.opts.pgLink(), d, partGraphs)
	if err != nil {
		return nil, func() {}, err
	}
	cp, err := newFalkorCopy(p.opts.falkor, d, on.store, keeper, func() *model.Registry { return servedRegistry(on) }, on.log)
	if err != nil {
		_ = closeRuns()
		return nil, func() {}, err
	}
	cp.stores, cp.base = keeper, ctx
	set := func() kernel.Hash {
		if on.held != nil {
			if h := on.held.now(); h != nil {
				return h.setHash
			}
		}
		return servedRegistry(on).Hash()
	}
	g := &graphDesk{stores: keeper, cp: cp, cat: on.store, loc: secretLocation{dataDir: p.opts.storeDataDir, keyFile: p.opts.sources.keyFile}, w: d, audit: on.audit,
		clock: d.clock, ids: d.ids, set: set, log: on.log, rec: keeper}
	cp.login = g.login
	// the graphs are brought to the set of the definitions the server holds when it changes, with no run of a source, and once at the start (ADR-0217)
	if on.follow != nil {
		on.follow.addAfterSwap(func() { cp.reconcileLater(ctx) })
	}
	cp.reconcileLater(ctx)
	return g, func() {
		cp.wg.Wait()
		closeLogged(closeRuns, on.log)
	}, nil
}

// offer gives the routes of the graph stores the desk; a server that has none (a nil desk) leaves them to say so.
func (g *graphDesk) offer(cfg *httpapi.Config, limits *kgread.AccountLimits) {
	if g != nil {
		cfg.GraphStores = g
		// the calls of the REST route of the graph are counted against the limits of the account with those of /mcp, in the same count (ADR-0213)
		cfg.GraphQuery = g.cypher(limits)
	}
}

// storeLevel is the highest sensitivity a store holds: an empty one is open.
func storeLevel(s graph.GraphStore) model.Sensitivity {
	if !s.MaxSensitivity.Valid() {
		return model.SensitivityOpen
	}
	return s.MaxSensitivity
}

func graphStoreInfoOf(s graph.GraphStore) httpapi.GraphStoreInfo {
	return httpapi.GraphStoreInfo{ID: s.ID, Kind: s.Kind, Addr: s.Addr, User: s.User, TLS: s.TLS, HasCA: s.CAPEM != "", PasswordSecret: s.PasswordSecret,
		MaxSensitivity: string(s.MaxSensitivity), CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt}
}

// refusal is a rule that a request broke, in the code of an invalid request, so that the route says it as a wrong field.
func refusal(err error) error { return kernel.Errorf(kernel.CodeInvalidValue, "%s", errText(err)) }

func (g *graphDesk) GraphStores(ctx context.Context) ([]httpapi.GraphStoreInfo, error) {
	all, err := g.stores.ListGraphStores(ctx)
	out := make([]httpapi.GraphStoreInfo, 0, len(all))
	for _, s := range all {
		out = append(out, graphStoreInfoOf(s))
	}
	return out, err
}

func (g *graphDesk) GraphStore(ctx context.Context, id string) (httpapi.GraphStoreInfo, error) {
	s, err := g.read(ctx, id)
	return graphStoreInfoOf(s), err
}

// read is the store of an id; one that is not there is kernel.CodeNotFound.
func (g *graphDesk) read(ctx context.Context, id string) (graph.GraphStore, error) {
	s, ok, err := g.stores.GraphStore(ctx, id)
	if err == nil && !ok {
		err = kernel.Errorf(kernel.CodeNotFound, "there is no graph store %q", id)
	}
	return s, err
}

// check says whether a store can be saved: its address and settings are usable, and the secret of its password is there and holds one.
func (g *graphDesk) check(ctx context.Context, s graph.GraphStore) error {
	cfg := falkorsink.Config{Addr: s.Addr, User: s.User, TLS: s.TLS}
	if s.CAPEM != "" {
		cfg.CAPEM = []byte(s.CAPEM)
	}
	if err := cfg.Check(); err != nil {
		return refusal(err)
	}
	if s.PasswordSecret == "" {
		return nil
	}
	if g.loc.dataDir == "" {
		return kernel.Errorf(kernel.CodeInvalidValue, "a password in a secret needs the server to be started with -store-data-dir, where the secrets are")
	}
	sec, err := openSecretStore(g.w, g.loc, secretRead)
	if err != nil {
		return kernel.Errorf(kernel.CodeInvalidValue, "cannot read the secret store: %s", errText(err))
	}
	defer func() { _ = sec.Close() }()
	meta, err := sec.svc.Describer().Get(ctx, s.PasswordSecret)
	switch {
	case err != nil && kernel.CodeOf(err) == kernel.CodeNotFound:
		return kernel.Errorf(kernel.CodeInvalidValue, "there is no secret %q: make it with praxium secret put (kind password)", s.PasswordSecret)
	case err != nil:
		return err
	case meta.Kind != secrets.KindPassword:
		return kernel.Errorf(kernel.CodeInvalidValue, "the secret %q is of kind %s: a graph store needs a secret of kind password", s.PasswordSecret, meta.Kind)
	}
	return nil
}

func (g *graphDesk) CreateGraphStore(ctx context.Context, in httpapi.GraphStoreInput) (httpapi.GraphStoreInfo, error) {
	now := g.clock.Now().UTC()
	s := graph.GraphStore{ID: in.ID, Kind: graph.GraphStoreKindFalkorDB, Addr: in.Addr, User: in.User, TLS: in.TLS, CAPEM: in.CAPEM,
		PasswordSecret: in.PasswordSecret, MaxSensitivity: model.Sensitivity(in.MaxSensitivity), CreatedAt: now, UpdatedAt: now}
	if err := g.check(ctx, s); err != nil {
		return httpapi.GraphStoreInfo{}, err
	}
	if err := g.stores.CreateGraphStore(ctx, s); err != nil {
		return httpapi.GraphStoreInfo{}, err
	}
	return graphStoreInfoOf(s), nil
}

func (g *graphDesk) ChangeGraphStore(ctx context.Context, id string, in httpapi.GraphStoreChange) (httpapi.GraphStoreInfo, error) {
	s, err := g.read(ctx, id)
	if err != nil {
		return httpapi.GraphStoreInfo{}, err
	}
	if in.Addr != nil {
		s.Addr = *in.Addr
	}
	if in.User != nil {
		s.User = *in.User
	}
	if in.TLS != nil {
		s.TLS = *in.TLS
	}
	if in.CAPEM != nil {
		s.CAPEM = *in.CAPEM
	}
	if in.PasswordSecret != nil {
		s.PasswordSecret = *in.PasswordSecret
	}
	moved := false
	if in.MaxSensitivity != nil {
		level := model.Sensitivity(*in.MaxSensitivity)
		if level == "" {
			level = model.SensitivityOpen
		}
		moved = level.Rank() != storeLevel(s).Rank()
		s.MaxSensitivity = level
	}
	s.UpdatedAt = g.clock.Now().UTC()
	if err := g.check(ctx, s); err != nil {
		return httpapi.GraphStoreInfo{}, err
	}
	if err := g.stores.UpdateGraphStore(ctx, s); err != nil {
		return httpapi.GraphStoreInfo{}, err
	}
	out := graphStoreInfoOf(s)
	out.ReloadRequired = moved // the graphs hold what the old level let in: they are loaded again (POST /v1/kgs/{kg}/graph-store:rebuild)
	return out, nil
}

func (g *graphDesk) DeleteGraphStore(ctx context.Context, id string) error {
	return g.stores.DeleteGraphStore(ctx, id)
}

// TestGraphStore connects to a store as a copy would and says how it went: a connection that fails is the result.
func (g *graphDesk) TestGraphStore(ctx context.Context, id string) (httpapi.GraphStoreTest, error) {
	s, err := g.read(ctx, id)
	if err != nil {
		return httpapi.GraphStoreTest{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, graphTestLimit)
	defer cancel()
	cfg, err := g.cp.connection(ctx, falkorPlace{via: viaGraphStore, store: s, addr: s.Addr})
	if err == nil {
		err = falkorsink.Test(ctx, cfg)
	}
	out := httpapi.GraphStoreTest{OK: err == nil, CheckedAt: g.clock.Now().UTC()}
	if err != nil {
		out.Code = string(kernel.CodeOf(err))
		if !strings.HasPrefix(out.Code, "falkordb_") {
			out.Code = string(falkorsink.CodeUnreachable)
		}
		out.Message = errText(err)
	}
	return out, nil
}

// login gives the user and the password of the secret of a graph store for one connection (openGraphStoreLogin, which is with the reading of
// sources: the one place that reaches the decryption of a secret).
func (g *graphDesk) login(ctx context.Context, s graph.GraphStore) (string, string, error) {
	return openGraphStoreLogin(ctx, g.w, g.loc, s, g.audit)
}

// KGGraph says where a KG is copied and how the last copy went.
func (g *graphDesk) KGGraph(ctx context.Context, kg graph.KG) (httpapi.KGGraph, error) {
	p, ok, err := g.cp.place(ctx, kg)
	if !ok {
		return httpapi.KGGraph{}, err
	}
	out := httpapi.KGGraph{}
	if p.via == viaGraphStore {
		out.Bound, out.Store, out.Graph = true, p.store.ID, p.graph
	}
	if err != nil { // a name that cannot be used: the binding is told, and there is no copy to tell of
		return out, nil
	}
	e := &httpapi.GraphExport{Via: p.via, Graph: p.graph, Running: g.cp.isRunning(kg.ID), Stale: g.cp.isStale(kg.ID)}
	st, found, err := g.cp.keeper.ExportState(ctx, kg.ID, p.key)
	if err != nil {
		return out, err
	}
	if found {
		e.Tried, e.Loaded, e.OK, e.Code, e.Whole, e.Cause = !st.At.IsZero(), st.Loaded, st.OK, st.Code, st.Full, st.Cause
		e.Nodes, e.Relationships, e.Removed, e.Seq, e.Generation, e.At = st.Nodes, st.Relations, st.Removed, st.Seq, st.Generation, st.At
	}
	out.Export = e
	return out, nil
}

// kg is the KG of a reference, which is main made now when it is not there and make says so (a run would make it with the same set).
func (g *graphDesk) kg(ctx context.Context, ref string, make bool) (graph.KG, error) {
	kg, err := g.cat.GetKG(ctx, ref)
	if err == nil || !make || kernel.CodeOf(err) != graph.CodeKGNotFound || ref != graph.MainAlias {
		return kg, err
	}
	id, err := kernel.NewID[graph.KGKind](g.ids, "kg")
	if err != nil {
		return graph.KG{}, err
	}
	kg, err = g.cat.CreateKG(ctx, graph.KG{ID: id, Name: graph.MainAlias, Role: graph.RoleProduction, State: graph.StateBuilding,
		DefinitionSetHash: g.set(), CreatedAt: g.clock.Now()})
	if kernel.CodeOf(err) == kernel.CodeConflict { // a run made it between the read and the make
		return g.cat.GetKG(ctx, ref)
	}
	if err == nil {
		g.log.Info("praxium made the KG main to give it a graph store", slog.String("kg", kg.ID.String()))
	}
	return kg, err
}

// BindKG makes a KG be copied into a graph store, or into none.
func (g *graphDesk) BindKG(ctx context.Context, ref string, to *httpapi.KGGraphRef) (graph.KG, error) {
	kg, err := g.kg(ctx, ref, true)
	if err != nil {
		return graph.KG{}, err
	}
	if to == nil {
		return kg, g.stores.ClearKGGraphStore(ctx, kg.ID)
	}
	if _, err := g.read(ctx, to.Store); err != nil {
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			return graph.KG{}, kernel.Errorf(kernel.CodeInvalidValue, "there is no graph store %q: register it first", to.Store)
		}
		return graph.KG{}, err
	}
	if _, err := boundGraphName(to.Graph, kg.Name); err != nil {
		return graph.KG{}, refusal(err)
	}
	return kg, g.stores.SetKGGraphStore(ctx, graph.KGGraphStore{KG: kg.ID, Store: to.Store, Graph: to.Graph})
}

// RebuildKG starts the whole copy of a KG in the background.
func (g *graphDesk) RebuildKG(ctx context.Context, ref string) (graph.KG, error) {
	kg, err := g.kg(ctx, ref, false)
	if err != nil {
		return graph.KG{}, err
	}
	_, ok, err := g.cp.place(ctx, kg)
	switch {
	case err != nil && !ok:
		return graph.KG{}, err
	case !ok:
		return graph.KG{}, kernel.Errorf(kernel.CodeConflict, "the KG %s is copied nowhere: bind it to a graph store first (PATCH /v1/kgs/%s) or start the server with -falkordb-addr", kg.Name, kg.Name)
	case err != nil:
		return graph.KG{}, refusal(err)
	}
	g.cp.rebuild(kg.ID, false)
	return kg, nil
}

// isRunning says whether this server copies the KG whole now.
func (c *falkorCopy) isRunning(kg graph.KGID) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running[kg]
}

// rebuild copies a KG whole in the background, unless this server already does; again says the one that runs began with the set of before, so another
// follows it (ADR-0217). The copy takes its turn with the copy after a run.
func (c *falkorCopy) rebuild(kg graph.KGID, again bool) {
	c.mu.Lock()
	if c.running[kg] {
		c.redo[kg] = c.redo[kg] || again
		c.mu.Unlock()
		return
	}
	c.running[kg] = true
	c.wg.Add(1)
	c.mu.Unlock()
	go func() {
		defer c.wg.Done()
		for more := true; more; {
			c.rebuildOnce(kg)
			c.mu.Lock()
			more = c.redo[kg] && c.base.Err() == nil
			delete(c.redo, kg)
			if !more {
				delete(c.running, kg)
			}
			c.mu.Unlock()
		}
	}()
}

func (c *falkorCopy) rebuildOnce(kg graph.KGID) {
	ctx, done := c.cancelable(kg)
	defer done()
	row, err := c.kgs.GetKG(c.base, kg.String())
	if err == nil {
		_, _, err = c.sync(ctx, row, true)
	}
	if err != nil && ctx.Err() != nil && c.base.Err() == nil {
		c.keepCanceled(row)
		return
	}
	if err != nil && c.log != nil {
		c.log.Warn("praxium could not copy the KG into FalkorDB again", slog.String("kg", kg.String()), slog.String("code", string(kernel.CodeOf(err))), slog.String("cause", ingest.CauseText(err)))
	}
}
