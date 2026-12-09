package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The tests of a server whose model changes while it runs (ADR-0152): every request takes the model the server holds when it starts
// and keeps it to its end. Every helper starts with hld.

// hldOrg is the standard model with an organization property on PhysicalServer.
func hldOrg(t *testing.T, base *model.Registry) *model.Registry {
	t.Helper()
	id, err := kernel.ParseID[model.PropertyKind]("pr.org.physical_server.hld_owner")
	if err != nil {
		t.Fatal(err)
	}
	vt, err := kernel.ParseID[model.ValueTypeKind]("vt.string")
	if err != nil {
		t.Fatal(err)
	}
	doc := model.Property{ID: id, AttrNo: model.OrgNumberBase + 7, Name: "org.hld_owner", ValueType: vt, ChangeClass: model.ChangeSlow}
	reg, errs := model.ComposeRegistry(base.Definitions(), []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.physical_server", []model.Property{doc})})
	if len(errs) > 0 {
		t.Fatalf("the model with the organization property: %v", errs)
	}
	return reg
}

// hldServer is a server over a scratch store with a small world, whose model is what current gives; it gives the server and the standard
// model the world was made with.
func hldServer(t *testing.T, current func(std *model.Registry) func() *model.Registry) (*httpapi.Server, *model.Registry) {
	t.Helper()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(7))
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
	if _, err := applier.Apply(ctx, kg.ID, lease, fx.World(1, 1, 2)); err != nil {
		t.Fatal(err)
	}
	engine, err := query.New(store, fx.Reg, clock)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := httpapi.New(httpapi.Config{
		Model: current(fx.Reg), Authenticator: fixedAuthenticator{token: testToken, roles: []access.Role{access.RoleViewer}}, Clock: clock,
		IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)), Version: "test", Queries: engine, KGs: store,
		// the test reads as fast as it can on a clock that does not move: it is about the model, not about the limits of calls
		Limits: httpapi.Limits{PerSecond: -1, Concurrent: -1},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return srv, fx.Reg
}

// hldCall sends a request with the token and gives the status, the ETag and the body.
func hldCall(h http.Handler, method, target, body string) (int, string, []byte) {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Header().Get("ETag"), rec.Body.Bytes()
}

// hldFindOwner is a find that filters on the organization property.
const hldFindOwner = `{"object_type":"PhysicalServer","attributes":[{"name":"org.hld_owner","op":"equals","values":["team-a"]}]}`

// [REQ-793]
// While the model the server holds is swapped again and again, reads of the model routes and of the KG go on and none fails; the routes
// answer with the model held, and the entity tag of a model route changes with it.
func TestHldTheRoutesReadTheModelTheServerHoldsWhileItChanges(t *testing.T) {
	var held atomic.Pointer[model.Registry]
	srv, std := hldServer(t, func(std *model.Registry) func() *model.Registry {
		held.Store(std)
		return held.Load
	})
	org := hldOrg(t, std)
	h := srv.Handler()
	stdStatus, stdTag, _ := hldCall(h, http.MethodGet, "/v1/object-types/PhysicalServer", "")
	held.Store(org)
	status, orgTag, body := hldCall(h, http.MethodGet, "/v1/object-types/PhysicalServer", "")
	if stdStatus != 200 || status != 200 || !bytes.Contains(body, []byte("org.hld_owner")) || orgTag == stdTag || orgTag == "" {
		t.Fatalf("the type of the model held: %d %d, tags %s %s: %s", stdStatus, status, stdTag, orgTag, body)
	}
	var ready struct {
		Data struct {
			ModelHash string `json:"model_hash"`
		} `json:"data"`
	}
	if _, _, raw := hldCall(h, http.MethodGet, "/v1/health/ready", ""); json.Unmarshal(raw, &ready) != nil || !strings.HasPrefix(org.Hash().String(), ready.Data.ModelHash) {
		t.Fatalf("the ready route names the model held: %s", raw)
	}

	var failed, done atomic.Int64
	var wg sync.WaitGroup
	stop := make(chan struct{})
	reads := []struct{ method, target, body string }{
		{http.MethodGet, "/v1/object-types/PhysicalServer", ""},
		{http.MethodGet, "/v1/object-types?limit=5", ""},
		{http.MethodGet, "/v1/health/ready", ""},
		{http.MethodPost, "/v1/kgs/main/queries:find", `{"object_type":"PhysicalServer","limit":5}`},
		{http.MethodGet, "/v1/kgs/main/objects?filter[object_type][equals]=Rack&limit=3", ""},
	}
	for i := range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				r := reads[(i+n)%len(reads)]
				if status, _, _ := hldCall(h, r.method, r.target, r.body); status != 200 {
					failed.Add(1)
				}
				done.Add(1)
			}
		}()
	}
	swaps := 0
	for ; done.Load() < 120; swaps++ {
		if swaps%2 == 0 {
			held.Store(std)
		} else {
			held.Store(org)
		}
		runtime.Gosched()
	}
	close(stop)
	wg.Wait()
	if failed.Load() != 0 || swaps < 2 {
		t.Fatalf("%d of %d reads failed while the model was swapped %d times", failed.Load(), done.Load(), swaps)
	}
}

// [REQ-793]
// A request takes the model once, when it starts: a find that filters on the organization property is read with the model that has it,
// even when the server holds another one by the time the query is parsed and answered. The next request takes the model held then.
func TestHldARequestKeepsTheModelItTookWhenItStarted(t *testing.T) {
	var calls atomic.Int64
	var armed atomic.Bool
	srv, _ := hldServer(t, func(std *model.Registry) func() *model.Registry {
		org := hldOrg(t, std)
		return func() *model.Registry {
			if armed.Load() && calls.Add(1) == 1 {
				return org
			}
			return std
		}
	})
	armed.Store(true)
	h := srv.Handler()
	status, _, body := hldCall(h, http.MethodPost, "/v1/kgs/main/queries:find", hldFindOwner)
	if status != 200 || calls.Load() != 1 {
		t.Fatalf("the request read the model %d times and answered %d: %s", calls.Load(), status, body)
	}
	status, _, body = hldCall(h, http.MethodPost, "/v1/kgs/main/queries:find", hldFindOwner)
	if status != 400 || !bytes.Contains(body, []byte("invalid_input.filter_field_unknown")) {
		t.Fatalf("the next request reads the standard model, which has no such attribute: %d %s", status, body)
	}
}

// [REQ-793]
// A server is made of a model, or of a function that gives one; without either it is refused.
func TestHldAServerNeedsAModel(t *testing.T) {
	cfg := httpapi.Config{Clock: kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)), IDs: kernel.NewSequentialIDs(),
		Logger: slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))}
	if _, err := httpapi.New(cfg); err == nil {
		t.Error("a server without a model was made")
	}
	cfg.Model = func() *model.Registry { return nil }
	if _, err := httpapi.New(cfg); err == nil {
		t.Error("a server whose function gives no model was made")
	}
}
