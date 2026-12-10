package alert

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The kinds of a rule (ADR-0216 decision 1): the closed list of what an alert may be about. It is the part of the list of ADR-0013 decision 5 that has a
// signal today. The kind anomaly (REQ-183) is in the list so that its place is kept, and a rule of it is refused until the detection exists.
const (
	// KindHealthWorsened is a resource that turned degraded or failing, whatever the check that says so.
	KindHealthWorsened = "health_worsened"
	// KindObjectiveMissed is an objective that is missed more than it is allowed (the check objective:<id> of the health).
	KindObjectiveMissed = "objective_missed"
	// KindNoData is data that did not come: a dataset that gave no record, a capture that is not whole, or a source that did not run on its schedule.
	KindNoData = "no_data"
	// KindExpectation is an expectation of a dataset that records broke.
	KindExpectation = "expectation_violated"
	// KindRunFailed is a run that ended as failed, or was stopped by a safeguard.
	KindRunFailed = "run_failed"
	// KindAnomaly is the place of the anomaly detection (REQ-183); no rule of it is accepted yet.
	KindAnomaly = "anomaly"
)

// Kinds is the closed list of the kinds of a rule, the specific ones first. A rule of a specific kind is chosen before a rule of health_worsened for the
// same root cause.
func Kinds() []string {
	return []string{KindRunFailed, KindNoData, KindExpectation, KindObjectiveMissed, KindHealthWorsened, KindAnomaly}
}

// The severities of a rule.
const (
	SevInfo     = "info"
	SevWarning  = "warning"
	SevCritical = "critical"
)

// DefaultRoute is the routing key of the rules the product brings and of a rule that names none.
const DefaultRoute = "default"

// kindOfCheck is the kind of rule that says what a check of the health is about, or "" for a check that only health_worsened covers.
func kindOfCheck(check string) string {
	switch check {
	case observe.CheckRunFailed, observe.CheckGuardBlocked:
		return KindRunFailed
	case observe.CheckNoData, observe.CheckCaptureIncomplete, observe.CheckStale:
		return KindNoData
	case observe.CheckExpectation:
		return KindExpectation
	}
	if strings.HasPrefix(check, observe.CheckObjectivePrefix) {
		return KindObjectiveMissed
	}
	return ""
}

// Match narrows a rule to some root causes.
type Match struct {
	// ResourceKind and ResourceID name the resource that is the root cause.
	ResourceKind string `json:"resource_kind,omitempty"`
	ResourceID   string `json:"resource_id,omitempty"`
	// Objective names the objective of a rule of the kind objective_missed.
	Objective string `json:"objective,omitempty"`
}

// RuleDoc is the document of a rule item as it is written (the definition kind alert_rule).
type RuleDoc struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Severity string `json:"severity,omitempty"`
	// Route is the routing key of whoever owns the alert: a key of the deployment that the webhook of it is set for, and no name of a person.
	Route string `json:"route,omitempty"`
	Match Match  `json:"match,omitempty"`
	// MinState is, for health_worsened, the state a root cause has to reach: degraded (the default) or failing.
	MinState string `json:"min_state,omitempty"`
	// Enabled is true when left out. A rule that is written with the id of one of the product's rules takes its place, and this turns it off.
	Enabled *bool `json:"enabled,omitempty"`
}

// The origins of a rule.
const (
	OriginBuiltin    = "builtin"
	OriginDefinition = "definition"
)

// Rule is a rule with its defaults filled in.
type Rule struct {
	RuleDoc
	Origin  string `json:"-"`
	Enabled bool   `json:"-"`
}

// Problem is one thing wrong with a document: where in it and what.
type Problem struct {
	Pointer string `json:"pointer"`
	// Code is the stable code of the problem (the Code constants of this file) and Params the values its sentence is made of (REQ-1272).
	Code    string         `json:"code"`
	Params  map[string]any `json:"params,omitempty"`
	Message string         `json:"message"`
}

// The codes of the problems of a rule document.
const (
	CodeBody            = "alert_rule.body.invalid"
	CodeUnknownField    = "alert_rule.field.unknown"
	CodeFieldType       = "alert_rule.field.type"
	CodeID              = "alert_rule.id.format"
	CodeKind            = "alert_rule.kind.value"
	CodeKindUnavailable = "alert_rule.kind.unavailable"
	CodeSeverity        = "alert_rule.severity.value"
	CodeRoute           = "alert_rule.route.format"
	CodeResourceKind    = "alert_rule.match.resource_kind.value"
	CodeResourceID      = "alert_rule.match.resource_id.invalid"
	CodeMatchObjective  = "alert_rule.match.objective.invalid"
	CodeMinState        = "alert_rule.min_state.invalid"
	CodeNameMismatch    = "alert_rule.id.name_mismatch"
)

// Severities are the severities of a rule, the lowest first.
func Severities() []string { return []string{SevInfo, SevWarning, SevCritical} }

// ResourceKinds are the kinds of resource a root cause can be, which a rule may name in match.resource_kind.
func ResourceKinds() []string { return append([]string(nil), resourceKinds...) }

// AvailableKinds are the kinds a rule may have now: Kinds without the one that has no detection yet.
func AvailableKinds() []string { return Kinds()[:len(Kinds())-1] }

// MinStates are the states health_worsened may ask a root cause to reach.
func MinStates() []string { return []string{observe.Degraded, observe.Failing} }

var (
	ruleIDForm = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	// resourceKinds are the kinds of resource a root cause can be.
	resourceKinds = []string{observe.ResSource, observe.ResDataset, observe.ResFeed, observe.ResPipeline, observe.ResObjectType, observe.ResAttribute, observe.ResLinkType}
)

// ValidRoute says whether a text is a routing key.
func ValidRoute(s string) bool { return ruleIDForm.MatchString(s) }

// ParseRule reads the body of a rule item: strictly (no field that is not named here), then by its kind.
func ParseRule(body []byte) (Rule, []Problem) {
	var doc RuleDoc
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		ptr, reason, params := kernel.DecodeProblem(err)
		code := map[string]string{"unknown_field": CodeUnknownField, "type": CodeFieldType}[reason]
		if code == "" {
			code = CodeBody
		}
		return Rule{}, []Problem{{Pointer: ptr, Code: code, Params: params, Message: "the body is not the document of an alert rule: " + err.Error()}}
	}
	return doc.Normalize(OriginDefinition)
}

// Normalize checks the document and fills the defaults.
func (d RuleDoc) Normalize(origin string) (Rule, []Problem) {
	r := Rule{RuleDoc: d, Origin: origin, Enabled: d.Enabled == nil || *d.Enabled}
	if r.Severity == "" {
		r.Severity = SevWarning
	}
	if r.Route == "" {
		r.Route = DefaultRoute
	}
	ps := r.checkHead()
	ps = append(ps, r.checkMatch()...)
	return r, ps
}

func problem(ptr, code string, params map[string]any, msg string) []Problem {
	return []Problem{{Pointer: ptr, Code: code, Params: params, Message: msg}}
}

// checkHead judges the id, the kind, the severity and the route of a rule.
func (r Rule) checkHead() []Problem {
	var ps []Problem
	if !ruleIDForm.MatchString(r.ID) {
		ps = append(ps, problem("/id", CodeID, nil, "the id is a lowercase name: a letter, then letters, digits, _ and -, up to 64 characters")...)
	}
	switch {
	case r.Kind == KindAnomaly:
		ps = append(ps, problem("/kind", CodeKindUnavailable, map[string]any{"kind": KindAnomaly}, "the kind anomaly is not available yet (the detection of anomalies, REQ-183, is not built)")...)
	case !contains(Kinds(), r.Kind):
		ps = append(ps, problem("/kind", CodeKind, map[string]any{"allowed": AvailableKinds()}, "the kind is one of "+strings.Join(Kinds()[:len(Kinds())-1], ", "))...)
	}
	if !contains([]string{SevInfo, SevWarning, SevCritical}, r.Severity) {
		ps = append(ps, problem("/severity", CodeSeverity, map[string]any{"allowed": Severities()}, "the severity is info, warning or critical")...)
	}
	if !ruleIDForm.MatchString(r.Route) {
		ps = append(ps, problem("/route", CodeRoute, nil, "the route is a routing key of the deployment: a lowercase name, and never the name of a person")...)
	}
	return ps
}

// checkMatch judges what the rule is narrowed to.
func (r Rule) checkMatch() []Problem {
	var ps []Problem
	m := r.Match
	if m.ResourceKind != "" && !contains(resourceKinds, m.ResourceKind) {
		ps = append(ps, problem("/match/resource_kind", CodeResourceKind, map[string]any{"allowed": ResourceKinds()}, "the resource kind is one of "+strings.Join(resourceKinds, ", "))...)
	}
	if m.ResourceID != "" && (!observe.SafeText(m.ResourceID) || m.ResourceKind == "") {
		ps = append(ps, problem("/match/resource_id", CodeResourceID, nil, "the resource id is the id of a resource in the definitions, and goes with resource_kind")...)
	}
	return append(ps, r.checkCondition()...)
}

// checkCondition judges the fields that belong to one kind of rule.
func (r Rule) checkCondition() []Problem {
	var ps []Problem
	m := r.Match
	if m.Objective != "" && (r.Kind != KindObjectiveMissed || !observe.SafeText(m.Objective)) {
		ps = append(ps, problem("/match/objective", CodeMatchObjective, nil, "an objective is named by a rule of the kind objective_missed, by its id")...)
	}
	if r.MinState != "" && (r.Kind != KindHealthWorsened || r.MinState != observe.Degraded && r.MinState != observe.Failing) {
		ps = append(ps, problem("/min_state", CodeMinState, map[string]any{"allowed": MinStates()}, "min_state is degraded or failing, and belongs to a rule of the kind health_worsened")...)
	}
	return ps
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Builtin is the rules the product brings (ADR-0013 decision 5): one for each kind that has a signal, all to the default route. A rule written with
// the same id takes the place of one of these, and turns it off with enabled false.
func Builtin() []Rule {
	mk := func(id, kind, sev string) Rule {
		r, _ := RuleDoc{ID: id, Kind: kind, Severity: sev, Route: DefaultRoute}.Normalize(OriginBuiltin)
		return r
	}
	return []Rule{
		mk("default-run-failed", KindRunFailed, SevCritical),
		mk("default-no-data", KindNoData, SevWarning),
		mk("default-expectation", KindExpectation, SevWarning),
		mk("default-objective", KindObjectiveMissed, SevWarning),
		mk("default-health", KindHealthWorsened, SevWarning),
	}
}

// Merge gives the rules in force: the built-in ones, with a rule of the definitions in place of the built-in one of the same id, in the order a root
// cause is matched by (the specific kinds first, and in each the rules that name more of the root cause first, then by id).
func Merge(builtin, defined []Rule) []Rule {
	by := map[string]Rule{}
	for _, r := range builtin {
		by[r.ID] = r
	}
	for _, r := range defined {
		by[r.ID] = r
	}
	out := make([]Rule, 0, len(by))
	for _, r := range by {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Kind == KindHealthWorsened, out[j].Kind == KindHealthWorsened
		if a != b {
			return b
		}
		if x, y := out[i].narrowness(), out[j].narrowness(); x != y {
			return x > y
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// narrowness is how many things the rule names of its root cause: a rule that names more is chosen before one that names less.
func (r Rule) narrowness() int {
	n := 0
	for _, v := range []string{r.Match.ResourceKind, r.Match.ResourceID, r.Match.Objective} {
		if v != "" {
			n++
		}
	}
	return n
}

// Matches says whether the rule is about the root cause.
func (r Rule) Matches(c observe.CauseRef) bool {
	if !r.Enabled || r.Kind == KindAnomaly {
		return false
	}
	if m := r.Match; m.ResourceKind != "" && m.ResourceKind != c.Kind || m.ResourceID != "" && m.ResourceID != c.ID {
		return false
	}
	switch r.Kind {
	case KindHealthWorsened:
		if r.MinState == observe.Failing {
			return c.State == observe.Failing
		}
		return observe.Bad(c.State)
	case KindObjectiveMissed:
		return kindOfCheck(c.Check) == KindObjectiveMissed && (r.Match.Objective == "" || c.Check == observe.CheckObjectivePrefix+r.Match.Objective)
	}
	return kindOfCheck(c.Check) == r.Kind
}

// Choose gives the first of the rules (in the order Merge gives) that is about the root cause.
func Choose(rules []Rule, c observe.CauseRef) (Rule, bool) {
	for _, r := range rules {
		if r.Matches(c) {
			return r, true
		}
	}
	return Rule{}, false
}

// View is the rule as the routes tell it.
func (r Rule) View() map[string]any {
	m := map[string]any{"rule_id": r.ID, "kind": r.Kind, "severity": r.Severity, "route": r.Route, "enabled": r.Enabled, "origin": r.Origin}
	if r.Match != (Match{}) {
		match := map[string]any{}
		for k, v := range map[string]string{"resource_kind": r.Match.ResourceKind, "resource_id": r.Match.ResourceID, "objective": r.Match.Objective} {
			if v != "" {
				match[k] = v
			}
		}
		m["match"] = match
	}
	if r.MinState != "" {
		m["min_state"] = r.MinState
	}
	return m
}

func (p Problem) String() string { return fmt.Sprintf("%s: %s", p.Pointer, p.Message) }
