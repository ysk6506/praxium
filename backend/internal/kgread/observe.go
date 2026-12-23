package kgread

import (
	"context"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The health of the data and what the reads say of it (ADR-0203, REQ-181, REQ-150, REQ-187). This is the one place where a caller's permission is turned into
// the scope the observability reads by: the scope is made from the read filter this service builds for the reads of the KG, so what a caller sees of the
// health, the quality and the signals is what its grants let it read of the KG, with the same grade cap. The row-level scope of the reads (ADR-0204) changes
// the read filter and this function alone.

// ReadyObserve says whether the server judges the health of its data; without it the routes answer server.unavailable.
func (s *Service) ReadyObserve() *Problem {
	if s.Observe == nil || s.KGs == nil {
		return &Problem{Code: "server.unavailable", Params: map[string]any{"reason": "observability_not_served"}}
	}
	return nil
}

// ObserveScope is what the caller of the request may see of the health, the quality and the signals of the KG. It is made of the same grants as the read filter
// of the KG and, for a caller whose grants cut the objects by conditions on scope keys (ADR-0204), of the row scope those grants make: the types the caller
// reads whole are the only ones whose numbers over the rows it reads (ADR-0203 decision 12).
func (s *Service) ObserveScope(ctx context.Context, req Request) (observe.Scope, *Problem) {
	ra, p := s.seen(ctx, req.Subject, req.KG)
	if p != nil {
		return observe.Scope{}, p
	}
	return s.scopeOf(ra), nil
}

// scopeOf is the scope of the grants of a caller in a KG.
func (s *Service) scopeOf(ra access.ReadAccess) observe.Scope {
	sc := ScopeOf(s.filterOf(ra), s.Registry)
	if sc.Whole() || !ra.Conditioned() || s.Registry == nil {
		return sc
	}
	return conditionedScope(s.Registry, ra)
}

// conditionedScope is the scope of a caller whose grants cut the objects by conditions: a type is seen when some grant covers it by its type and by having the
// scope keys the grant names (the read filter judges a type with no object at hand by what a grant may let through of it, and an object by its keys), at the
// highest sensitivity of the grants that cover it, and it is read whole only where a rule of the row scope covers every object of it.
func conditionedScope(reg *model.Registry, ra access.ReadAccess) observe.Scope {
	covers := make([]*model.RowScope, len(ra.Triples))
	for i, t := range ra.Triples {
		covers[i] = rowScopeOf(reg, access.ReadAccess{Triples: []access.ReadTriple{t}})
	}
	decide := func(name string) (bool, model.Sensitivity) {
		t, ok := reg.ObjectTypeByName(name)
		if !ok {
			return false, ""
		}
		seen, best := false, access.GradeOpen
		for i, tr := range ra.Triples {
			if covers[i].Covers(t.TypeNo) {
				seen, best = true, access.HigherGrade(best, tr.Max)
			}
		}
		return seen, model.Sensitivity(best)
	}
	return observe.NewScope(reg, false, false, decide).WithRows(wholeTypes(reg, rowScopeOf(reg, ra)))
}

// rowScopeOf is the row scope the grants of a subject make: the same value the queries of the subject read by.
func rowScopeOf(reg *model.Registry, ra access.ReadAccess) *model.RowScope {
	rules := make([]model.ScopeRule, 0, len(ra.Triples))
	for _, t := range ra.Triples {
		r := model.ScopeRule{Conditions: t.Conditions}
		for _, m := range t.Types {
			r.Types = append(r.Types, model.ScopeSelector{Kind: m.Kind, Ref: m.ID})
		}
		rules = append(rules, r)
	}
	return model.NewRowScope(reg, rules)
}

// wholeTypes says, for the name of a type, whether the row scope lets every object of it be read.
func wholeTypes(reg *model.Registry, rs *model.RowScope) func(string) bool {
	return func(name string) bool {
		t, ok := reg.ObjectTypeByName(name)
		return ok && rs.Whole(t.TypeNo)
	}
}

// ScopeOf makes the scope of a read filter: the types a grant covers and the highest sensitivity it lets through for each.
func ScopeOf(rf query.ReadFilter, reg *model.Registry) observe.Scope {
	if rf.Exact() && rf.Floor() == model.SensitivityConfidential {
		return observe.WholeScope()
	}
	decide := func(name string) (bool, model.Sensitivity) {
		if reg == nil {
			return false, ""
		}
		t, ok := reg.ObjectTypeByName(name)
		if !ok {
			return false, ""
		}
		d := rf.Decide(query.Target{Type: t})
		return d.Visible, d.Cap
	}
	return observe.NewScope(reg, false, rf.Exact(), decide)
}

// observeProblem turns an error of the observability into a problem of the catalogue.
func (s *Service) observeProblem(req Request, err error, resource string) *Problem {
	switch kernel.CodeOf(err) {
	case kernel.CodeNotFound:
		return NotFound(resource, req.Object)
	case observe.CodeRowScope:
		return &Problem{Code: "permission.not_in_scope", Params: map[string]any{"reason": "row_scope_aggregate", "kg": req.KG}}
	}
	return s.Refuse(req, err)
}

// withHint puts the hint of the answer into its meta. An agent gets the brief one (ADR-0190). A hint that cannot be made is left out: the answer is what was
// asked for, and the hint says nothing of it.
func (s *Service) withHint(ctx context.Context, req Request, meta map[string]any, reads []access.TypeRead) map[string]any {
	if s.Observe == nil || meta == nil || len(reads) == 0 {
		return meta
	}
	in := make([]observe.Read, 0, len(reads))
	for _, r := range reads {
		in = append(in, observe.Read{Type: r.Type, Attributes: r.Attributes})
	}
	sc, p := s.ObserveScope(ctx, req)
	if p != nil {
		return meta
	}
	h, err := s.Observe.Hint(ctx, req.KG, in, req.Agent, sc)
	if err != nil {
		if s.Log != nil {
			s.Log.Warn("the health hint of an answer could not be made", "error", err.Error(), "trace_id", req.Trace)
		}
		return meta
	}
	meta["health_hint"] = h.View()
	return meta
}

// Health reads the health of the KG the caller sees.
func (s *Service) Health(ctx context.Context, req Request) (observe.HealthView, *Problem) {
	if p := s.ReadyObserve(); p != nil {
		return observe.HealthView{}, p
	}
	sc, p := s.ObserveScope(ctx, req)
	if p != nil {
		return observe.HealthView{}, p
	}
	v, err := s.Observe.Health(ctx, req.KG, sc)
	if err != nil {
		return v, s.observeProblem(req, err, "kg")
	}
	return v, nil
}

// HealthOf reads the health of one resource with what is downstream of it. A resource the caller does not see is not found.
func (s *Service) HealthOf(ctx context.Context, req Request, kind, id string) (observe.HealthDetail, *Problem) {
	if p := s.ReadyObserve(); p != nil {
		return observe.HealthDetail{}, p
	}
	sc, p := s.ObserveScope(ctx, req)
	if p != nil {
		return observe.HealthDetail{}, p
	}
	req.Object = kind + "/" + id
	d, err := s.Observe.Detail(ctx, req.KG, kind, id, sc)
	if err != nil {
		return d, s.observeProblem(req, err, "health")
	}
	return d, nil
}

// Objectives gives where the objectives about what the caller sees stand.
func (s *Service) Objectives(ctx context.Context, req Request) ([]observe.Status, *Problem) {
	if p := s.ReadyObserve(); p != nil {
		return nil, p
	}
	sc, p := s.ObserveScope(ctx, req)
	if p != nil {
		return nil, p
	}
	out, err := s.Observe.Objectives(ctx, req.KG, sc)
	if err != nil {
		return nil, s.observeProblem(req, err, "kg")
	}
	return out, nil
}

// Signals reads the raw points of the metrics the caller sees, newest first.
func (s *Service) Signals(ctx context.Context, req Request, q observe.SeriesQuery) ([]observe.Signal, bool, *Problem) {
	if p := s.ReadyObserve(); p != nil {
		return nil, false, p
	}
	sc, p := s.ObserveScope(ctx, req)
	if p != nil {
		return nil, false, p
	}
	q.KG = req.KG
	out, truncated, err := s.Observe.Signals(ctx, q, sc)
	if err != nil {
		return nil, false, s.observeProblem(req, err, "kg")
	}
	return out, truncated, nil
}

// healthBody is the body of the question health (kg-queries.md, data-observability.md 11): one resource, or the resources of some kinds and states.
type healthBody struct {
	ResourceKind  string   `json:"resource_kind"`
	ResourceID    string   `json:"resource_id"`
	ResourceKinds []string `json:"resource_kinds"`
	States        []string `json:"states"`
	Include       []string `json:"include"`
	Limit         int      `json:"limit"`
}

// healthDefaultLimit and healthMaxLimit are how many resources the question gives.
const (
	healthDefaultLimit = 100
	healthMaxLimit     = 500
)

// AskHealth reads the body of the question health and asks it: the state of one resource (with what is downstream of it when include says so) or the
// summary and the resources of some kinds and states. The answer is what the caller may see, and it says whether something was hidden.
func (s *Service) AskHealth(ctx context.Context, req Request, body io.Reader) (Result[any], *Problem) {
	var none Result[any]
	var b healthBody
	if p := DecodeBody(body, &b); p != nil {
		return none, p
	}
	limit, p := healthInput(b)
	if p != nil {
		return none, p
	}
	if b.ResourceKind != "" {
		d, p := s.HealthOf(ctx, req, b.ResourceKind, b.ResourceID)
		if p != nil {
			return none, p
		}
		view := d.View()
		if !slices.Contains(b.Include, "downstream") {
			delete(view, "downstream")
		}
		return Result[any]{Data: map[string]any{"resource": view}, Meta: map[string]any{}}, nil
	}
	v, p := s.Health(ctx, req)
	if p != nil {
		return none, p
	}
	return healthList(v, b, limit), nil
}

// healthList is the summary and the resources the question matched, cut at the limit.
func healthList(v observe.HealthView, b healthBody, limit int) Result[any] {
	kinds := map[string]int{}
	items := []map[string]any{}
	matching := 0
	for _, r := range v.Rows {
		if len(b.ResourceKinds) > 0 && !slices.Contains(b.ResourceKinds, r.Kind) || len(b.States) > 0 && !slices.Contains(b.States, r.State) {
			continue
		}
		matching++
		kinds[r.Kind]++
		if len(items) < limit {
			items = append(items, r.View())
		}
	}
	return Result[any]{Data: map[string]any{"summary": summaryOf(v, matching, kinds), "items": items}, Meta: healthMeta(v, matching > len(items))}
}

// healthInput checks the body of the question health and gives the limit of the list (the default when none is given).
func healthInput(b healthBody) (int, *Problem) {
	bad := func(ptr, reason string) (int, *Problem) {
		return 0, fieldProblem(field(ptr, "invalid_input.field", map[string]any{"reason": reason}))
	}
	if (b.ResourceKind == "") != (b.ResourceID == "") {
		return bad("/resource_id", "resource_kind and resource_id come together")
	}
	for i, in := range b.Include {
		if in != "downstream" && in != "checks" {
			return bad("/include/"+strconv.Itoa(i), "include is checks or downstream")
		}
	}
	for i, st := range b.States {
		if !slices.Contains(healthStates, st) {
			return bad("/states/"+strconv.Itoa(i), "a state is one of "+strings.Join(healthStates, ", "))
		}
	}
	if b.Limit < 0 || b.Limit > healthMaxLimit {
		return bad("/limit", "the limit is from 1 to 500")
	}
	if b.Limit == 0 {
		return healthDefaultLimit, nil
	}
	return b.Limit, nil
}

var healthStates = []string{observe.Healthy, observe.Degraded, observe.Failing, observe.Paused, observe.Unknown, observe.AffectedUpstream}

// summaryOf says how many resources the caller sees, by state, and how many of them the question matched, by kind.
func summaryOf(v observe.HealthView, matching int, byKind map[string]int) map[string]any {
	states := map[string]int{}
	for _, st := range healthStates {
		states[st] = v.ByState[st]
	}
	out := map[string]any{"total": len(v.Rows), "by_state": states, "matching": matching, "by_kind": byKind}
	if v.Waiting != nil {
		out["waiting"] = v.Waiting
	}
	return out
}

// HealthSummary is the summary of the health the caller sees, in the form the question health gives it (total, by_state, matching, by_kind): REST and the tool
// kg_health say the same words. matching is how many resources the question or the filters of the list matched and byKind counts them by kind.
func HealthSummary(v observe.HealthView, matching int, byKind map[string]int) map[string]any {
	if byKind == nil {
		byKind = map[string]int{}
	}
	return summaryOf(v, matching, byKind)
}

// healthMeta is what rides beside the health: whether something was left out of it because the caller does not see it (the number only for a caller whose
// scope may be told), and whether the list was cut at its limit.
func healthMeta(v observe.HealthView, truncated bool) map[string]any {
	m := map[string]any{"truncated": truncated, "some_hidden": v.AnyHid}
	if v.Hidden != nil {
		m["hidden_count"] = *v.Hidden
	}
	return m
}

// qualityBody is the body of the question quality: which metrics of which resource, over which time, and whether to compare the newest point with the one before it.
type qualityBody struct {
	Metrics      []string `json:"metrics"`
	ResourceKind string   `json:"resource_kind"`
	ResourceID   string   `json:"resource_id"`
	Since        string   `json:"since"`
	Until        string   `json:"until"`
	Limit        int      `json:"limit"`
	Compare      bool     `json:"compare"`
}

// qualityInput reads the body of the question quality.
func qualityInput(b qualityBody) (observe.QualityQuery, *Problem) {
	q := observe.QualityQuery{Metrics: b.Metrics, Kind: b.ResourceKind, ID: b.ResourceID, Limit: b.Limit, Compare: b.Compare}
	if (b.ResourceKind == "") != (b.ResourceID == "") {
		return q, fieldProblem(field("/resource_id", "invalid_input.field", map[string]any{"reason": "resource_kind and resource_id come together"}))
	}
	if b.Limit < 0 || b.Limit > 500 {
		return q, fieldProblem(field("/limit", "invalid_input.field", map[string]any{"reason": "the limit is from 1 to 500 points of a series"}))
	}
	for key, dst := range map[string]*time.Time{"since": &q.Since, "until": &q.Until} {
		text := map[string]string{"since": b.Since, "until": b.Until}[key]
		if text == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, text)
		if err != nil {
			return q, fieldProblem(field("/"+key, "invalid_input.field_format", map[string]any{"expected": "a time in RFC 3339"}))
		}
		*dst = t.UTC()
	}
	return q, nil
}

// AskQuality reads the body of the question quality and asks it: the numbers of the quality of the KG kept at each version (fill ratio, the ratios of fact,
// assumed and unknown, orphans, duplicates, conflicts, freshness), as series by resource, with the comparison of the newest two points when asked.
func (s *Service) AskQuality(ctx context.Context, req Request, body io.Reader) (Result[any], *Problem) {
	var none Result[any]
	var b qualityBody
	if p := DecodeBody(body, &b); p != nil {
		return none, p
	}
	q, p := qualityInput(b)
	if p != nil {
		return none, p
	}
	if p := s.ReadyObserve(); p != nil {
		return none, p
	}
	sc, p := s.ObserveScope(ctx, req)
	if p != nil {
		return none, p
	}
	ans, err := s.Observe.Quality(ctx, req.KG, q, sc)
	if err != nil {
		return none, s.observeProblem(req, err, "kg")
	}
	series := make([]map[string]any, 0, len(ans.Series))
	for _, sr := range ans.Series {
		series = append(series, sr.View())
	}
	measured := make([]map[string]any, 0, len(ans.Measured))
	for _, m := range ans.Measured {
		measured = append(measured, m.View())
	}
	return Result[any]{Data: map[string]any{"measured": measured, "series": series}, Meta: map[string]any{"some_hidden": ans.AnyHid}}, nil
}
