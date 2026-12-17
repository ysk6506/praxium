package httpapi_test

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// kgWorld is a server over a scratch store that holds one production KG with a small world.
type kgWorld struct {
	*harness
	store *graph.ScratchStore
	kg    graph.KG
	batch graph.Batch
}

// sampleRackID is the id of the first rack of the world, which the samples of the KG routes name.
var sampleRackID = func() string {
	fx, err := graph.NewFixture()
	if err != nil {
		panic(err)
	}
	return fx.RackID(fx.SiteID("S00"), "R00").String()
}()

// newKGHarness loads 2 sites with 2 racks each and 3 servers in every rack.
func newKGHarness(t *testing.T, roles ...access.Role) *kgWorld {
	t.Helper()
	return buildKGWorld(t, kgOptions{}, roles...)
}

// kgOptions varies the world of a test: a model whose server model attribute is
// restricted, and a wrapper around the store the KG routes read from.
type kgOptions struct {
	restricted bool
	wrap       func(*graph.ScratchStore) httpapi.KGSource
	// reads is the reader over the query schema the built-in reads are made by; nil reads the snapshots of the store.
	reads kgread.Reader
	// audit is the audit record of the server (ADR-0201: the reads are written to it).
	audit access.AuditLog
	// observe makes the observability of the server (ADR-0203) over the store and the KG of the world; nil gives the server none.
	observe func(store *graph.ScratchStore, kg graph.KG, reg *model.Registry, clock kernel.Clock) *observe.Service
	// alerts makes the alerts of the server (ADR-0216) over the observability; nil gives the server none.
	alerts func(obs *observe.Service, clock kernel.Clock) *alert.Service
	// events is the log of events the server serves (fed by the test); nil gives the server none.
	events *events.Log
	// grants is the store of the grants the server judges the reads by (nil: the roles alone); scopeKeys makes the label of a failure domain (attribute 35) a
	// scope key of the types that have it, so that a grant can cut their rows by it (ADR-0204).
	grants    access.GrantStore
	scopeKeys bool
	// rackLabels gives the racks the labels alpha and beta in turn (the scope key of attribute 35), so that a grant of a label reads some of them.
	rackLabels bool
	// limits is the account limits the server shares with the other entries (ADR-0213); nil gives the server none.
	limits *kgread.AccountLimits
	// calls is the limit of the requests of an account (the zero value is the default); the samples of every route are more than the default burst.
	calls httpapi.Limits
	// sealed seals a version of the KG after the world is loaded; graphs is the service of the graph stores the KGs are copied by (nil: none).
	sealed bool
	graphs httpapi.GraphStoreService
	// duplicates makes the candidates for duplicates (ADR-0242) the server keeps for the KG of the world; nil gives the server none.
	duplicates func(kg graph.KG) kgread.DuplicateBook
	// trials is the service of the trial ingests the server has (ADR-0245); nil gives the server none.
	trials httpapi.TrialIngests
	// changes and kinds are the definitions the routes that write them use (a decision about a candidate is a proposal of the kind identity_exceptions); nil gives the server none.
	changes httpapi.DefinitionChangesSource
	kinds   httpapi.DefinitionKinds
	solo    bool
	// clock is the clock of the world, when the test moves it; nil gives a clock that stays where it is.
	clock *kernel.ManualClock
	// kgAdmin is the service of the life of a KG (ADR-0254) the server has; nil gives the server none.
	kgAdmin httpapi.KGAdmin
	// authn replaces the one person of the world with the accounts it knows (nil: one token with the roles of the call).
	authn access.Authenticator
}

func buildKGWorld(t *testing.T, opts kgOptions, roles ...access.Role) *kgWorld {
	t.Helper()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	if opts.restricted {
		defs := fx.Reg.Definitions().Clone()
		restrict := func(props []model.Property) {
			for j := range props {
				if props[j].AttrNo == graph.AttrServerModel {
					props[j].Sensitivity = model.SensitivityRestricted
				}
			}
		}
		for i := range defs.ObjectTypes {
			restrict(defs.ObjectTypes[i].Properties)
		}
		for i := range defs.Traits {
			restrict(defs.Traits[i].Properties)
		}
		if fx.Reg, err = model.NewRegistry(defs); err != nil {
			t.Fatal(err)
		}
	}
	if opts.scopeKeys {
		defs := fx.Reg.Definitions().Clone()
		mark := func(props []model.Property) {
			for j := range props {
				props[j].ScopeKey = props[j].AttrNo == 35
			}
		}
		for i := range defs.ObjectTypes {
			mark(defs.ObjectTypes[i].Properties)
		}
		for i := range defs.Traits {
			mark(defs.Traits[i].Properties)
		}
		if fx.Reg, err = model.NewRegistry(defs); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	clock := opts.clock
	if clock == nil {
		clock = kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	}
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(5))
	store := graph.NewScratchStore()
	kg, err := graph.NewTestKG(ctx, store, fx.Reg, ids, clock, graph.KGSpec{Name: "main-kg", Role: graph.RoleProduction})
	if err != nil {
		t.Fatal(err)
	}
	applier, err := graph.NewApplier(store, fx.Reg, graph.NewTestKeyProvider("h"), clock, ids, graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := applier.Acquire(ctx, kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	batch := fx.World(2, 2, 3)
	server, _ := fx.Reg.ObjectTypeByName("PhysicalServer")
	for i := range batch.Objects {
		if o := &batch.Objects[i]; o.Type == server.ID {
			o.Attrs = map[int]graph.Attr{graph.AttrServerModel: {Value: "M1", Grade: model.GradeFact, Basis: model.BasisConfigured,
				SourceTime: "2030-01-01T10:00:00Z", SourceRef: "src-inventory"}}
		}
	}
	if opts.rackLabels {
		rack, _ := fx.Reg.ObjectTypeByName("Rack")
		n := 0
		for i := range batch.Objects {
			if o := &batch.Objects[i]; o.Type == rack.ID {
				if o.Attrs == nil {
					o.Attrs = map[int]graph.Attr{}
				}
				o.Attrs[35] = graph.Attr{Value: []string{"alpha", "beta"}[n%2], Grade: model.GradeFact, Basis: model.BasisConfigured}
				n++
			}
		}
	}
	if _, err := applier.Apply(ctx, kg.ID, lease, batch); err != nil {
		t.Fatal(err)
	}
	if opts.sealed {
		if _, err := applier.Seal(ctx, kg.ID, lease, graph.SealSync); err != nil {
			t.Fatal(err)
		}
	}
	engine, err := query.New(store, fx.Reg, clock)
	if err != nil {
		t.Fatal(err)
	}
	if len(roles) == 0 {
		roles = []access.Role{access.RoleViewer}
	}
	var kgs httpapi.KGSource = store
	if opts.wrap != nil {
		kgs = opts.wrap(store)
	}
	logs := &bytes.Buffer{}
	var obs *observe.Service
	if opts.observe != nil {
		obs = opts.observe(store, kg, fx.Reg, clock)
	}
	var alerts *alert.Service
	if opts.alerts != nil {
		alerts = opts.alerts(obs, clock)
	}
	var dups kgread.DuplicateBook
	if opts.duplicates != nil {
		dups = opts.duplicates(kg)
	}
	var authn access.Authenticator = fixedAuthenticator{token: testToken, roles: roles}
	if opts.authn != nil {
		authn = opts.authn
	}
	srv, err := httpapi.New(httpapi.Config{
		Registry: fx.Reg, Authenticator: authn, Clock: clock, IDs: kernel.NewSequentialIDs(),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test", Queries: engine, KGs: kgs, Reads: opts.reads, Audit: opts.audit, Observe: obs, Alerts: alerts, Events: opts.events, EventsFed: opts.events != nil, Grants: opts.grants, ReadLimits: opts.limits, Limits: opts.calls, GraphStores: opts.graphs, Duplicates: dups, TrialIngests: opts.trials, Changes: opts.changes, DefinitionKinds: opts.kinds, SoloApproval: opts.solo, KGAdmin: opts.kgAdmin,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &kgWorld{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, store: store, kg: kg, batch: batch}
}
