package httpapi

import (
	"github.com/ysk6506/praxium/backend/internal/access"
	"sort"
)

// routeSpec is one route the server registers: the same facts the contract
// states in x-required-role. The conformance test compares this table with the
// contract's paths in both directions.
type routeSpec struct {
	method string
	path   string
	roles  []string
	handle func(*call)
	// mux is the pattern the router gets when it differs from path: the router has no `{id}:verb` segment, so an
	// action path is routed on `{name}` and the handler reads the verb (ADR-0044). Routes() still shows path.
	mux string
	// stream says that the route answers a text/event-stream, so that an Accept of that type is acceptable.
	stream bool
	// deny says what a caller who holds none of the roles of the route is told, for a route whose roles are not the whole rule (the roles that may take the step
	// are fewer than the roles that reach the route, so that the role that reaches it to be told what it lacks is not named as one that may take it).
	deny *denial
}

// denial is the answer to a caller that the route refuses for its roles: the ability and the roles that hold it, and what the caller wanted to do.
type denial struct {
	ability access.Ability
	roles   []string
	action  string
}

// muxPath is the pattern to register with the router.
func (r routeSpec) muxPath() string {
	if r.mux != "" {
		return r.mux
	}
	return r.path
}

// Route is the public face of a routeSpec: what `praxium api routes` prints.
type Route struct {
	Method string   `json:"method"`
	Path   string   `json:"path"`
	Roles  []string `json:"roles"`
	// Safe says the route changes nothing, so it asks for no Idempotency-Key (ADR-0241).
	Safe bool `json:"safe"`
	// OwnID says the route asks for no Idempotency-Key because the body carries the id it is kept once by (ADR-0241).
	OwnID bool `json:"own_id"`
}

// Routes returns the routes a server registers, sorted by path and method.
// It builds the table without a server, so a check can list the routes cheaply.
func Routes() []Route {
	s := &Server{}
	specs := s.routeSpecs()
	out := make([]Route, 0, len(specs))
	for _, spec := range specs {
		out = append(out, Route{Method: spec.method, Path: spec.path, Roles: spec.roles, Safe: spec.isSafe(), OwnID: spec.keptOnceByOwnID()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Method < out[j].Method
	})
	return out
}

func post(path string, roles []string, h func(*call)) routeSpec {
	return routeSpec{method: "POST", path: path, roles: roles, handle: h}
}

func get(path string, roles []string, h func(*call)) routeSpec {
	return routeSpec{method: "GET", path: path, roles: roles, handle: h}
}

var (
	anyone = []string{RoleAnonymous}
	authed = []string{RoleAuthenticated}
	reader = []string{RoleRead}
)

// routeSpecs is the route table of the first alpha. A route that is not here
// is either in the contract's planned registry or not designed yet.
func (s *Server) routeSpecs() []routeSpec {
	specs := []routeSpec{
		get("/v1/health/live", anyone, (*call).healthLive),
		get("/v1/health/ready", anyone, (*call).healthReady),
		get("/v1/health/started", anyone, (*call).healthStarted),
		get("/v1/contract", authed, (*call).contractDocument),
		get("/v1/problems/{code}", anyone, (*call).problemDetail),
		get("/v1/catalog", authed, (*call).listCatalogs),
		get("/v1/catalog/link-meanings", authed, listHandler(func(l *registryLists) *listDef { return l.meanings })),
		get("/v1/catalog/channels", authed, listHandler(func(l *registryLists) *listDef { return l.channels })),
		get("/v1/catalog/error-codes", authed, (*call).listErrorCodes),
		get("/v1/catalog/reason-codes", authed, listHandler(func(l *registryLists) *listDef { return l.reasonCodes })),
		get("/v1/roles", authed, listHandler(func(l *registryLists) *listDef { return l.roles })),
		get("/v1/value-types", reader, listHandler(func(l *registryLists) *listDef { return l.valueTypes })),
		get("/v1/layers", reader, listHandler(func(l *registryLists) *listDef { return l.layers })),
	}
	specs = append(specs, registryRoutes()...)
	specs = append(specs, kgRoutes()...)
	specs = append(specs, kgAdminRoutes()...)
	specs = append(specs, uploadRoutes()...)
	specs = append(specs, overlayBatchRoutes()...)
	specs = append(specs, versionRoutes()...)
	specs = append(specs, duplicateRoutes()...)
	specs = append(specs, identityEventRoutes()...)
	specs = append(specs, ingestRoutes()...)
	specs = append(specs, timelineRoutes()...)
	specs = append(specs, graphStoreRoutes()...)
	specs = append(specs, queryRoutes()...)
	specs = append(specs, graphQueryRoutes()...)
	specs = append(specs, definitionsRoutes()...)
	specs = append(specs, serverInfoRoutes()...)
	specs = append(specs, definitionItemRoutes()...)
	specs = append(specs, proposalWriteRoutes()...)
	specs = append(specs, definitionKindRoutes()...)
	specs = append(specs, sourceOpRoutes()...)
	specs = append(specs, trialRoutes()...)
	specs = append(specs, secretRoutes()...)
	specs = append(specs, webhookKeyRoutes()...)
	specs = append(specs, secretHoldRoutes()...)
	specs = append(specs, lineageRoutes()...)
	specs = append(specs, changeRoutes()...)
	specs = append(specs, grantRoutes()...)
	specs = append(specs, usageRoutes()...)
	specs = append(specs, observeRoutes()...)
	specs = append(specs, alertRoutes()...)
	specs = append(specs, switchRoutes()...)
	specs = append(specs, eventRoutes()...)
	specs = append(specs, meRoutes()...)
	return append(specs, identityRoutes()...)
}

// registryRoutes are the read routes of the type registry (rest-api-resources-data.md).
func registryRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/object-types", reader, listHandler(func(l *registryLists) *listDef { return l.objectTypes })),
		get("/v1/object-types/{type_id}", reader, (*call).objectTypeDetail),
		get("/v1/link-types", reader, listHandler(func(l *registryLists) *listDef { return l.linkTypes })),
		get("/v1/link-types/{link_type_id}", reader, (*call).linkTypeDetail),
		get("/v1/link-types/{link_type_id}/bindings", reader, (*call).linkTypeBindings),
		get("/v1/action-types", reader, listHandler(func(l *registryLists) *listDef { return l.actionTypes })),
		get("/v1/action-types/{action_type_id}", reader, (*call).actionTypeDetail),
		get("/v1/traits", reader, listHandler(func(l *registryLists) *listDef { return l.traits })),
		get("/v1/traits/{trait_id}", reader, (*call).traitDetail),
		get("/v1/identifier-schemes", reader, listHandler(func(l *registryLists) *listDef { return l.schemes })),
		get("/v1/identifier-schemes/{scheme_id}", reader, (*call).schemeDetail),
	}
}
