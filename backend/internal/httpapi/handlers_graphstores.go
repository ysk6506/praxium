package httpapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// The routes of the graph stores and of the choice of the graph store of each KG (ADR-0173). A graph store is a FalkorDB the server copies
// KGs into (ADR-0172): where it is and how to log in. They are the transport of the service of the copy: they judge the role, read the
// request, ask the service and say its answer or its refusal in the words of the contract. The password of a store is never in a request or
// an answer: a store names a secret of the secret store, and an answer says that name and nothing of what the secret holds.

// GraphStoreService is what the routes need of the graph stores and of the copy of the KGs into them.
type GraphStoreService interface {
	GraphStores(ctx context.Context) ([]GraphStoreInfo, error)
	GraphStore(ctx context.Context, id string) (GraphStoreInfo, error)
	CreateGraphStore(ctx context.Context, in GraphStoreInput) (GraphStoreInfo, error)
	ChangeGraphStore(ctx context.Context, id string, in GraphStoreChange) (GraphStoreInfo, error)
	DeleteGraphStore(ctx context.Context, id string) error
	TestGraphStore(ctx context.Context, id string) (GraphStoreTest, error)
	// KGGraph says where a KG is copied and how the last copy went.
	KGGraph(ctx context.Context, kg graph.KG) (KGGraph, error)
	// BindKG makes the KG copied into a graph store, or into none (nil: the default of the server). A KG that is not there is made when
	// it is main.
	BindKG(ctx context.Context, ref string, to *KGGraphRef) (graph.KG, error)
	// RebuildKG starts the whole copy of the KG again in the background and says the KG; a KG that is copied nowhere is a conflict.
	RebuildKG(ctx context.Context, ref string) (graph.KG, error)
}

// GraphStoreInfo is a graph store as an answer shows it: never the password, only the name of the secret that holds it.
type GraphStoreInfo struct {
	ID             string
	Kind           string
	Addr           string
	User           string
	TLS            bool
	HasCA          bool
	PasswordSecret string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// GraphStoreInput is what makes a graph store.
type GraphStoreInput struct {
	ID             string `json:"id"`
	Addr           string `json:"addr"`
	User           string `json:"user"`
	TLS            bool   `json:"tls"`
	CAPEM          string `json:"ca_pem"`
	PasswordSecret string `json:"password_secret"`
}

// GraphStoreChange is what a change of a graph store says; a field that is nil stays. An empty text clears a user, a certificate
// authority or a password secret.
type GraphStoreChange struct {
	Addr           *string `json:"addr"`
	User           *string `json:"user"`
	TLS            *bool   `json:"tls"`
	CAPEM          *string `json:"ca_pem"`
	PasswordSecret *string `json:"password_secret"`
}

// GraphStoreTest is how a try to connect to a graph store went.
type GraphStoreTest struct {
	OK        bool
	Code      string
	Message   string
	CheckedAt time.Time
}

// KGGraphRef is the graph store a KG is bound to, and the name of its graph there ("": the default name).
type KGGraphRef struct {
	Store string `json:"id"`
	Graph string `json:"graph"`
}

// KGGraph is where a KG is copied. Bound says that the KG has a graph store of its own; the export is there when the KG is copied at all.
type KGGraph struct {
	Bound  bool
	Store  string
	Graph  string
	Export *GraphExport
}

// GraphExport is how the copy of a KG went, as the last try left it.
type GraphExport struct {
	Via           string
	Graph         string
	Tried         bool
	Loaded        bool
	OK            bool
	Code          string
	Whole         bool
	Nodes         int64
	Relationships int64
	Removed       int64
	Seq           int64
	Generation    int
	At            time.Time
	Running       bool
}

// graphAdmins are the roles that may see and change where the KGs are copied.
var graphAdmins = []string{"admin", "operator"}

func graphStoreRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/graph-stores", graphAdmins, (*call).listGraphStores),
		post("/v1/graph-stores", graphAdmins, (*call).createGraphStore),
		get("/v1/graph-stores/{store_id}", graphAdmins, (*call).getGraphStore),
		{method: http.MethodPatch, path: "/v1/graph-stores/{store_id}", roles: graphAdmins, handle: (*call).changeGraphStore},
		{method: http.MethodDelete, path: "/v1/graph-stores/{store_id}", roles: graphAdmins, handle: (*call).deleteGraphStore},
		{method: http.MethodPost, path: "/v1/graph-stores/{store_id}:test", roles: graphAdmins, handle: (*call).testGraphStore, mux: "/v1/graph-stores/{store_action}"},
		{method: http.MethodPatch, path: "/v1/kgs/{kg}", roles: graphAdmins, handle: (*call).changeKG},
		post("/v1/kgs/{kg}/graph-store:rebuild", graphAdmins, (*call).rebuildKGGraph),
	}
}

var (
	graphStoreID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
	secretIDForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
)

// graphService is the service of the graph stores, or the answer of a server that has none: a store that keeps no record of them (memory,
// file) says so by the state of the resource, as the acceptance of the definitions does. It is asked after the role is judged.
func (c *call) graphService() (GraphStoreService, bool) {
	if c.s.graphs == nil {
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "graph-store", "reason": "the store of this server keeps no graph stores: use -store postgres"})
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.graphs, true
}

// graphError answers an error of the service as a problem. The text of a refusal is the rule it broke and holds no secret, so it is safe to
// show; any other error is the store's, and the caller is told to retry, not what is wrong inside.
func (c *call) graphError(err error, resource, id string) {
	switch kernel.CodeOf(err) {
	case kernel.CodeInvalidValue:
		c.fail("invalid_input.field", map[string]any{"message": kgread.PlainMessage(err)})
	case kernel.CodeNotFound:
		c.notFound(resource, id)
	case kernel.CodeConflict:
		c.fail("conflict.state_not_allowed", map[string]any{"resource": resource, "id": id, "message": kgread.PlainMessage(err)})
	case graph.CodeKGNotFound:
		c.failErr(err)
	default:
		c.s.log.Error("the graph store service failed", "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", nil)
	}
}

func graphStoreView(s GraphStoreInfo) map[string]any {
	return map[string]any{
		"id": s.ID, "kind": s.Kind, "addr": s.Addr, "user": s.User, "tls": s.TLS, "has_ca": s.HasCA,
		"password_secret": textOrNil(s.PasswordSecret), "has_password": s.PasswordSecret != "",
		"created_at": s.CreatedAt.UTC().Format(time.RFC3339), "updated_at": s.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func graphStoreList(items []GraphStoreInfo) *listDef {
	d := &listDef{
		filters: map[string][]string{"id": opsText},
		sorts:   []string{"id", "created_at"}, defSort: []string{"id"},
	}
	for _, s := range items {
		d.rows = append(d.rows, row{id: s.ID, out: graphStoreView(s), vals: map[string]any{"id": s.ID, "created_at": s.CreatedAt.UTC().Format(time.RFC3339)}})
	}
	return finishFields(d, "id", "kind", "addr", "user", "tls", "has_ca", "password_secret", "has_password", "created_at", "updated_at")
}

// addrErrors says what is wrong with the form of an address host:port; what the address may reach is the service's to judge.
func addrErrors(pointer, addr string) []fieldError {
	host, port, err := net.SplitHostPort(addr)
	n, perr := strconv.Atoi(port)
	if addr == "" {
		return []fieldError{field(pointer, "invalid_input.field_required", map[string]any{})}
	}
	if err != nil || host == "" || perr != nil || n < 1 || n > 65535 || strings.ContainsAny(addr, " \t\r\n/@") {
		return []fieldError{field(pointer, "invalid_input.field_format", map[string]any{"expected": "host:port"})}
	}
	return nil
}

func secretErrors(pointer, id string) []fieldError {
	if id != "" && !secretIDForm.MatchString(id) {
		return []fieldError{field(pointer, "invalid_input.field_format", map[string]any{"expected": "the id of a secret"})}
	}
	return nil
}

// listGraphStores serves GET /v1/graph-stores.
func (c *call) listGraphStores() {
	svc, ok := c.graphService()
	if !ok {
		return
	}
	items, err := svc.GraphStores(c.r.Context())
	if err != nil {
		c.graphError(err, "graph-store", "")
		return
	}
	c.serveList(graphStoreList(items), "graph-stores", "", nil)
}

// getGraphStore serves GET /v1/graph-stores/{store_id}.
func (c *call) getGraphStore() {
	svc, ok := c.graphService()
	if !ok {
		return
	}
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	id := c.r.PathValue("store_id")
	st, err := svc.GraphStore(c.r.Context(), id)
	if err != nil {
		c.graphError(err, "graph-store", id)
		return
	}
	c.ok(graphStoreView(st), nil)
}

// createGraphStore serves POST /v1/graph-stores. The body has no password: the store names the secret that holds it.
func (c *call) createGraphStore() {
	svc, ok := c.graphService()
	if !ok {
		return
	}
	var body GraphStoreInput
	if !c.readIdempotent(&body) {
		return
	}
	var errs []fieldError
	switch {
	case body.ID == "":
		errs = append(errs, field("/id", "invalid_input.field_required", map[string]any{}))
	case !graphStoreID.MatchString(body.ID):
		errs = append(errs, field("/id", "invalid_input.field_format", map[string]any{"expected": "an id of a graph store: a to z, 0 to 9, _ and -, starting with a letter"}))
	}
	errs = append(errs, addrErrors("/addr", body.Addr)...)
	errs = append(errs, secretErrors("/password_secret", body.PasswordSecret)...)
	if len(errs) > 0 {
		c.fail("invalid_input.field", nil, errs...)
		return
	}
	st, err := svc.CreateGraphStore(c.r.Context(), body)
	if err != nil {
		c.graphError(err, "graph-store", body.ID)
		return
	}
	c.audit("graph_store_created", "store_id", st.ID, "addr", st.Addr)
	c.w.Header().Set("Location", "/v1/graph-stores/"+st.ID)
	c.created(graphStoreView(st))
}

// changeGraphStore serves PATCH /v1/graph-stores/{store_id}.
func (c *call) changeGraphStore() {
	svc, ok := c.graphService()
	if !ok {
		return
	}
	id := c.r.PathValue("store_id")
	var body GraphStoreChange
	if !c.readBody(&body) {
		return
	}
	var errs []fieldError
	if body.Addr != nil {
		errs = append(errs, addrErrors("/addr", *body.Addr)...)
	}
	if body.PasswordSecret != nil {
		errs = append(errs, secretErrors("/password_secret", *body.PasswordSecret)...)
	}
	if len(errs) > 0 {
		c.fail("invalid_input.field", nil, errs...)
		return
	}
	st, err := svc.ChangeGraphStore(c.r.Context(), id, body)
	if err != nil {
		c.graphError(err, "graph-store", id)
		return
	}
	c.audit("graph_store_changed", "store_id", st.ID)
	c.ok(graphStoreView(st), nil)
}

// deleteGraphStore serves DELETE /v1/graph-stores/{store_id}: a store that a KG is copied into is a conflict.
func (c *call) deleteGraphStore() {
	svc, ok := c.graphService()
	if !ok {
		return
	}
	id := c.r.PathValue("store_id")
	if err := svc.DeleteGraphStore(c.r.Context(), id); err != nil {
		c.graphError(err, "graph-store", id)
		return
	}
	c.audit("graph_store_deleted", "store_id", id)
	c.ok(map[string]any{"id": id, "deleted": true}, nil)
}

// testGraphStore serves POST /v1/graph-stores/{store_id}:test: a connection is tried and its result is the answer, a failure of the
// connection included (it is the result asked for, not a failure of the call).
func (c *call) testGraphStore() {
	svc, ok := c.graphService()
	if !ok {
		return
	}
	id, ok := c.actionID("store_action", "test")
	if !ok || !c.readIdempotent(&struct{}{}) {
		return
	}
	res, err := svc.TestGraphStore(c.r.Context(), id)
	if err != nil {
		c.graphError(err, "graph-store", id)
		return
	}
	c.ok(map[string]any{"ok": res.OK, "code": textOrNil(res.Code), "message": textOrNil(res.Message), "checked_at": res.CheckedAt.UTC().Format(time.RFC3339)}, nil)
}

// graphViews adds where a KG is copied to the view of the KG: null and null for a server that copies nowhere.
func (c *call) graphViews(kg graph.KG, view map[string]any) {
	view["graph_store"], view["graph_export"] = nil, nil
	if c.s.graphs == nil {
		return
	}
	g, err := c.s.graphs.KGGraph(c.r.Context(), kg)
	if err != nil {
		c.s.log.Warn("praxium could not tell where a KG is copied", "kg", kg.ID.String(), "error", err.Error(), "trace_id", c.trace)
		return
	}
	if g.Bound {
		view["graph_store"] = map[string]any{"id": g.Store, "graph": g.Graph}
	}
	if e := g.Export; e != nil {
		out := map[string]any{"via": e.Via, "graph": e.Graph, "loaded": e.Loaded, "ok": nil, "code": textOrNil(e.Code), "whole": e.Whole,
			"nodes": e.Nodes, "relationships": e.Relationships, "removed": e.Removed, "change_seq": e.Seq, "generation": e.Generation,
			"at": nil, "running": e.Running}
		if e.Tried {
			out["ok"], out["at"] = e.OK, e.At.UTC().Format(time.RFC3339)
		}
		view["graph_export"] = out
	}
}

// kgAnswer says a KG with where it is copied.
func (c *call) kgAnswer(kg graph.KG) (map[string]any, bool) {
	head, err := c.s.kgs.Head(c.r.Context(), kg.ID)
	if err != nil {
		c.failErr(err)
		return nil, false
	}
	view := kgView(kg, head)
	c.graphViews(kg, view)
	return view, true
}

// kgChangeBody is the body of PATCH /v1/kgs/{kg}: graph_store is the one thing a KG lets be changed here.
type kgChangeBody struct {
	GraphStore json.RawMessage `json:"graph_store"`
}

// changeKG serves PATCH /v1/kgs/{kg}: the KG is copied into the graph store named, or into none (null); a KG that is not there is made when
// it is main, which a run would make as well.
func (c *call) changeKG() {
	svc, ok := c.graphService()
	if !ok || !c.graphReady() {
		return
	}
	var body kgChangeBody
	if !c.readBody(&body) {
		return
	}
	var to *KGGraphRef
	switch raw := strings.TrimSpace(string(body.GraphStore)); {
	case raw == "":
		c.fail("invalid_input.field", nil, field("/graph_store", "invalid_input.field_required", map[string]any{}))
		return
	case raw != "null":
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		to = &KGGraphRef{}
		if err := dec.Decode(to); err != nil {
			c.fail("invalid_input.field", nil, field("/graph_store", "invalid_input.field_format", map[string]any{"expected": "an object with id and graph, or null"}))
			return
		}
		if !graphStoreID.MatchString(to.Store) {
			c.fail("invalid_input.field", nil, field("/graph_store/id", "invalid_input.field_format", map[string]any{"expected": "an id of a graph store"}))
			return
		}
	}
	ref := c.r.PathValue("kg")
	kg, err := svc.BindKG(c.r.Context(), ref, to)
	if err != nil {
		c.graphError(err, "kg", ref)
		return
	}
	store := ""
	if to != nil {
		store = to.Store
	}
	c.audit("kg_graph_store_changed", "kg", kg.ID.String(), "store_id", store)
	view, ok := c.kgAnswer(kg)
	if !ok {
		return
	}
	c.ok(view, map[string]any{"allowed_actions": c.allowedActions("kg", kg.ID.String())})
}

// rebuildKGGraph serves POST /v1/kgs/{kg}/graph-store:rebuild: the whole copy starts in the background and the answer is the KG, 202.
func (c *call) rebuildKGGraph() {
	svc, ok := c.graphService()
	if !ok || !c.graphReady() || !c.readIdempotent(&struct{}{}) {
		return
	}
	ref := c.r.PathValue("kg")
	kg, err := svc.RebuildKG(c.r.Context(), ref)
	if err != nil {
		c.graphError(err, "kg", ref)
		return
	}
	c.audit("kg_graph_store_rebuild_asked", "kg", kg.ID.String())
	view, ok := c.kgAnswer(kg)
	if !ok {
		return
	}
	if out, is := view["graph_export"].(map[string]any); is { // a copy that ended before this answer was made was still asked for now
		out["running"] = true
	}
	c.w.Header().Set("Location", "/v1/kgs/"+kg.ID.String())
	c.accepted(view, map[string]any{"allowed_actions": c.allowedActions("kg", kg.ID.String())})
}
