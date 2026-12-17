package httpapi

import (
	"slices"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// Who the caller is and what the server offers (ADR-0224, REQ-1310 and REQ-1311): GET /v1/me tells the caller its roles, what its grants cover and up to which
// grade, and which features the server has; GET /v1/capabilities lists the features of the server with their limits. A screen reads them once after it signs in
// and hides what the caller may not do and the server does not offer, instead of trying a call and reading the error. They are hints: every call is judged
// again. Neither holds a token, a secret or the value of a source; the grants and the limits are of the caller and of the server, and nothing of anyone else.

// APIVersion is the version of the API the server speaks (the first segment of its paths).
const APIVersion = "v1"

func meRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/me", authed, (*call).me),
		get("/v1/capabilities", authed, (*call).capabilities),
	}
}

// EventSettings are the settings of the events the composition root gives, which the answer of the capabilities tells: how often a run tells its progress,
// and when and how often a KG tells that its metrics moved (ADR-0224). Zero is not told.
type EventSettings struct {
	ProgressEvery    time.Duration
	MetricsThreshold float64
	MetricsEvery     time.Duration
}

// featureView is one feature of the server: whether it is on, the numbers that bound it, what else was set for it, and what turns it on when it is off.
type featureView struct {
	id      string
	enabled bool
	limits  map[string]any
	options map[string]any
	needs   *feature
}

func (f featureView) view() map[string]any {
	limits, options := f.limits, f.options
	if limits == nil {
		limits = map[string]any{}
	}
	if options == nil {
		options = map[string]any{}
	}
	var needs any
	if !f.enabled && f.needs != nil {
		n := map[string]any{"flag": nil, "store": nil}
		if f.needs.flag != "" {
			n["flag"] = f.needs.flag
		}
		if f.needs.store != "" {
			n["store"] = f.needs.store
		}
		needs = n
	}
	return map[string]any{"id": f.id, "enabled": f.enabled, "limits": limits, "options": options, "needs": needs}
}

// features lists what the server was started with, in the order of the ids.
func (s *Server) features() []featureView {
	out := []featureView{
		s.featureAccess(), s.featureAlerts(), s.featureBuiltInReads(), s.featureChangesView(), s.featureCORS(), s.featureEvents(), s.featureGraphQuery(), s.featureGraphStoresView(),
		s.featureIdentity(), s.featureIngestion(), s.featureKGs(), s.featureObservability(), s.featureOIDC(), s.featureQueries(), s.featureSecrets(), s.featureStream(),
		s.featureTrialIngests(), s.featureWebUI(),
	}
	slices.SortFunc(out, func(a, b featureView) int {
		switch {
		case a.id < b.id:
			return -1
		case a.id > b.id:
			return 1
		}
		return 0
	})
	return out
}

func (s *Server) featureKGs() featureView {
	return featureView{id: "kgs", enabled: s.kgs != nil}
}

func (s *Server) featureAccess() featureView {
	return featureView{id: featureAccess.name, enabled: s.grants != nil, needs: &featureAccess, options: map[string]any{"audit_record": s.audits != nil}}
}

func (s *Server) featureIdentity() featureView {
	return featureView{id: "identity", enabled: s.dir != nil, needs: &featureAccess}
}

func (s *Server) featureOIDC() featureView {
	return featureView{id: "oidc", enabled: s.oidc, needs: &feature{flag: "-oidc-issuer"}}
}

func (s *Server) featureCORS() featureView {
	f := featureView{id: "cors", enabled: s.cors != nil, needs: &feature{flag: "-api-allowed-origins"}}
	if s.cors != nil {
		secs, _ := strconv.Atoi(s.cors.maxAge)
		f.limits = map[string]any{"preflight_max_age_seconds": secs}
	}
	return f
}

func (s *Server) featureWebUI() featureView {
	return featureView{id: "web_ui", enabled: s.ui != nil, needs: &feature{flag: "-web"}}
}

func (s *Server) featureBuiltInReads() featureView {
	f := featureView{id: "built_in_reads", enabled: s.reads != nil, needs: &featureQueries}
	if s.reads != nil && s.readLimits != nil {
		set := s.readLimits.Settings()
		f.limits = map[string]any{"objects_read_per_hour": set.ObjectsPerHour, "concurrent_calls": set.Concurrent, "calls_per_minute": set.PerMinute}
	}
	return f
}

func (s *Server) featureQueries() featureView {
	return featureView{id: featureQueries.name, enabled: s.qsvc != nil, needs: &featureQueries}
}

func (s *Server) featureGraphQuery() featureView {
	return featureView{id: featureGraphQuery.name, enabled: s.cypher != nil, needs: &feature{name: featureGraphQuery.name, flag: "-falkordb-addr", store: "postgres"}}
}

func (s *Server) featureGraphStoresView() featureView {
	return featureView{id: featureGraphStores.name, enabled: s.graphs != nil, needs: &featureGraphStores}
}

func (s *Server) featureIngestion() featureView {
	f := featureView{id: featureIngest.name, enabled: s.ingest != nil, needs: &featureIngest}
	if s.ingest != nil {
		f.limits = map[string]any{"max_running_runs": ingestsvc.MaxRunning, "max_envelope_bytes": ingestsvc.MaxEnvelopeBytes}
	}
	return f
}

// featureTrialIngests is the trial ingests with the limits of the server (ADR-0245).
func (s *Server) featureTrialIngests() featureView {
	f := featureView{id: "trial_ingests", enabled: s.trials != nil, needs: &featureIngest}
	if s.trials != nil {
		l := s.trials.Limits()
		f.limits = map[string]any{"max_requests": l.MaxRequests, "max_requests_cap": l.MaxRequestsCap, "max_records": l.MaxRecords, "max_records_cap": l.MaxRecordsCap,
			"max_seconds": l.MaxSeconds, "max_seconds_cap": l.MaxSecondsCap, "max_concurrent": l.MaxConcurrent}
	}
	return f
}

func (s *Server) featureStream() featureView {
	_, ok := s.ingest.(StreamService)
	f := featureView{id: "stream", enabled: s.ingest != nil && ok, needs: &featureIngest}
	if f.enabled {
		f.limits = map[string]any{"max_events_per_request": ingestsvc.MaxStreamPush, "max_body_bytes": MaxStreamBytes}
	}
	return f
}

func (s *Server) featureChangesView() featureView {
	f := featureView{id: featureChanges.name, enabled: s.changes != nil, needs: &featureChanges}
	if s.changes != nil {
		f.options = map[string]any{"solo_approval": s.soloApproval, "auto_merge": s.autoMerge}
	}
	return f
}

func (s *Server) featureSecrets() featureView {
	f := featureView{id: "secrets", enabled: s.secrets != nil, needs: &featureIngest}
	if s.secrets != nil {
		f.limits = map[string]any{"rotation_days": s.rotationDays}
	}
	return f
}

func (s *Server) featureObservability() featureView {
	return featureView{id: "observability", enabled: s.observe != nil, needs: &feature{flag: "-source-ingestion", store: "postgres"}}
}

func (s *Server) featureAlerts() featureView {
	return featureView{id: "alerts", enabled: s.alerts != nil, needs: &feature{flag: "-source-ingestion", store: "postgres"}}
}

// featureEvents is the events: the log is kept in the memory of the server and fed by the runs, the definitions and the observability.
func (s *Server) featureEvents() featureView {
	max, age := s.events.Limits()
	f := featureView{id: "events", enabled: s.eventsFed || s.changes != nil, needs: &featureIngest}
	f.limits = map[string]any{
		"retained_events": max, "retention_seconds": int(age / time.Second), "stream_connections_per_account": s.eventConns,
		"heartbeat_seconds": int(s.eventBeat / time.Second), "page_default": defaultEventLimit, "page_max": maxEventLimit,
		"object_ids_per_event": events.MaxObjectIDs, "object_ids_per_filter": maxEventObjects, "series_per_metrics_event": events.MaxMetricRefs,
	}
	if s.eventSettings.ProgressEvery > 0 {
		f.limits["progress_every_seconds"] = s.eventSettings.ProgressEvery.Seconds()
	}
	if s.eventSettings.MetricsEvery > 0 {
		f.limits["metrics_change_every_seconds"] = s.eventSettings.MetricsEvery.Seconds()
	}
	if s.eventSettings.MetricsThreshold > 0 {
		f.limits["metrics_change_threshold"] = s.eventSettings.MetricsThreshold
	}
	return f
}

// serverLimits are the limits every caller meets.
func (s *Server) serverLimits() map[string]any {
	l := s.calls.limits
	return map[string]any{"requests_per_second": l.PerSecond, "request_burst": l.Burst, "concurrent_requests": l.Concurrent, "max_body_bytes": s.maxBody, "total_cap": s.totalCap}
}

// capabilities serves GET /v1/capabilities.
func (c *call) capabilities() {
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	list := c.s.features()
	out := make([]map[string]any, 0, len(list))
	for _, f := range list {
		out = append(out, f.view())
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(map[string]any{"api_version": APIVersion, "version": c.s.version, "features": out, "limits": c.s.serverLimits()}, nil)
}

// enabledFeatures are the ids of the features that are on.
func (s *Server) enabledFeatures() []string {
	out := []string{}
	for _, f := range s.features() {
		if f.enabled {
			out = append(out, f.id)
		}
	}
	return out
}

// me serves GET /v1/me.
func (c *call) me() {
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	grants, ok := c.myGrants()
	if !ok {
		return
	}
	now := c.s.clock.Now()
	roles := roleNames(c.subject.Roles)
	abilities := []string{}
	for _, a := range c.abilitiesOf() {
		abilities = append(abilities, string(a))
	}
	scope, ceiling := c.scopeOf(grants, now)
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(map[string]any{
		"subject":   map[string]any{"id": c.subject.ID, "kind": string(c.subject.Kind), "display_name": c.subject.DisplayName, "roles": roles},
		"abilities": abilities, "scope": scope, "grade_ceiling": ceiling,
		"features": c.s.enabledFeatures(), "server": map[string]any{"version": c.s.version, "api_version": APIVersion},
	}, nil)
}

// myGrants reads the grants of the caller; a server that keeps none has no records, and every role of the caller covers everything.
func (c *call) myGrants() ([]access.Grant, bool) {
	if c.s.grants == nil {
		return nil, true
	}
	grants, err := c.s.grants.GrantsOf(c.r.Context(), c.subject.ID)
	if err != nil {
		c.s.log.Error("praxium could not read the grants of a caller", "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", map[string]any{"reason": "grants_not_read"})
		return nil, false
	}
	return grants, true
}

// abilitiesOf lists what the roles of the caller may do, in the order of the role table.
func (c *call) abilitiesOf() []access.Ability {
	var out []access.Ability
	for _, a := range access.Abilities() {
		if c.subject.HoldsAny(access.RolesFor(a)...) {
			out = append(out, a)
		}
	}
	return out
}

// scopeOf says what the roles of the caller cover: the roles that no grant limits (they cover everything), and the grants that hold now. A role that has grant
// records is covered by those that hold now only, so one whose grants are all revoked or past covers nothing. ceiling is the highest grade the caller reads
// (nil when it reads nothing).
func (c *call) scopeOf(grants []access.Grant, now time.Time) (map[string]any, any) {
	under := map[access.Role]bool{}
	for _, g := range grants {
		under[g.Role] = true
	}
	unrestricted := []string{}
	var ceiling access.Grade
	reads, whole := false, false
	for _, r := range c.subject.Roles {
		if under[r] {
			continue
		}
		unrestricted, whole = append(unrestricted, string(r)), true
		if r.IncludesRead() {
			ceiling, reads = access.HigherGrade(ceiling, access.GradeOpen), true
		}
	}
	active := []map[string]any{}
	for _, g := range grants {
		if !g.Active(now) || !c.subject.Holds(g.Role) {
			continue
		}
		active = append(active, grantSummary(g))
		whole = whole || g.Scope.Whole()
		if g.Role.IncludesRead() {
			ceiling, reads = access.HigherGrade(ceiling, gradeOf(g)), true
		}
	}
	var out any
	if reads {
		out = string(ceiling)
	}
	return map[string]any{"whole": whole, "unrestricted_roles": unrestricted, "grants": active}, out
}

// gradeOf is the grade a grant lets through: a grant that names none lets through the open ones.
func gradeOf(g access.Grant) access.Grade {
	if g.MaxGrade.Valid() {
		return g.MaxGrade
	}
	return access.GradeOpen
}

// grantSummary is a grant of the caller as it tells what it covers: the KGs, and the sources, types, layers and mappings it names (none named is all), the
// conditions on the objects it reads, and the highest grade it lets through. It names no one else and no value of an object.
func grantSummary(g access.Grant) map[string]any {
	by := map[string][]string{}
	for _, m := range g.Scope.Members {
		by[m.Kind] = append(by[m.Kind], m.ID)
	}
	conds := make(map[string]any, len(g.Scope.Conditions))
	for k, v := range g.Scope.Conditions {
		conds[k] = nonNilStrings(v)
	}
	return map[string]any{
		"id": g.ID, "role": string(g.Role), "max_grade": string(gradeOf(g)), "expires_at": timeText(g.ExpiresAt),
		"scope": map[string]any{
			"kgs": nonNilStrings(g.Scope.KGs), "sources": nonNilStrings(by[access.MemberSource]), "types": nonNilStrings(by[access.MemberType]),
			"layers": nonNilStrings(by[access.MemberLayer]), "mappings": nonNilStrings(by[access.MemberMapping]), "object_conditions": conds,
		},
	}
}
