package observe

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The objectives (data-observability.md 6, REQ-182): a target a feed, a type or an attribute has to keep, declared as an item of the definition store of the kind
// objective, and judged each time the health is evaluated. What the judgements say is the miss ratio of a period; an objective that misses more than it is
// allowed is a reason for the health of its target to be degraded.

// The kinds of an objective this unit judges. The kinds of the design that need signals this unit does not give (competency_fill, latency, lag, ...) are
// not accepted yet and say so.
const (
	ObjFreshness = "freshness"
	ObjFillRate  = "fill_rate"
	ObjValidity  = "validity"
	ObjVolume    = "volume"
)

// The severities of an objective.
const (
	SevInfo     = "info"
	SevWarning  = "warning"
	SevCritical = "critical"
)

// Defaults of an objective that does not say: the period a miss ratio is counted over and the share of judgements that may miss (assumptions, defaults.md).
const (
	DefaultPeriod      = 28 * 24 * time.Hour
	DefaultAllowedMiss = 0.05
)

// Target is what an objective is about: a feed, an object type or an attribute (as Type.attribute).
type Target struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Threshold is the number an objective compares: within is the age a freshness may reach, min and max are the bounds of a fill rate (min), a validity (max, the
// share of records that may be a problem) and a volume (both, in records).
type Threshold struct {
	Within string   `json:"within,omitempty"`
	Min    *float64 `json:"min,omitempty"`
	Max    *float64 `json:"max,omitempty"`
}

// ObjectiveDoc is the document of an objective item as it is written.
type ObjectiveDoc struct {
	ID          string    `json:"id"`
	Target      Target    `json:"target"`
	Kind        string    `json:"kind"`
	Threshold   Threshold `json:"threshold"`
	Period      string    `json:"period,omitempty"`
	AllowedMiss *float64  `json:"allowed_miss,omitempty"`
	Severity    string    `json:"severity,omitempty"`
}

// Objective is an objective with the defaults filled in and the spans read.
type Objective struct {
	ObjectiveDoc
	Within      time.Duration `json:"-"`
	PeriodSpan  time.Duration `json:"-"`
	MissAllowed float64       `json:"-"`
}

// Problem is one thing wrong with a document: where in it and what.
type Problem struct {
	Pointer string `json:"pointer"`
	// Code is the stable code of the problem (the Code constants of this file) and Params the values its sentence is made of (REQ-1272).
	Code    string         `json:"code"`
	Params  map[string]any `json:"params,omitempty"`
	Message string         `json:"message"`
}

// The codes of the problems of an objective document.
const (
	CodeBody          = "objective.body.invalid"
	CodeUnknownField  = "objective.field.unknown"
	CodeFieldType     = "objective.field.type"
	CodeID            = "objective.id.format"
	CodeTargetID      = "objective.target_id.format"
	CodeSeverity      = "objective.severity.value"
	CodePeriod        = "objective.period.range"
	CodeAllowedMiss   = "objective.allowed_miss.range"
	CodeKind          = "objective.kind.value"
	CodeTargetKind    = "objective.target_kind.value"
	CodeWithin        = "objective.threshold.within"
	CodeThresholdOnly = "objective.threshold.within_only"
	CodeFillRate      = "objective.threshold.fill_rate"
	CodeValidity      = "objective.threshold.validity"
	CodeVolume        = "objective.threshold.volume"
	CodeNameMismatch  = "objective.id.name_mismatch"
)

// ObjectiveSeverities are the severities of an objective, the lowest first.
func ObjectiveSeverities() []string { return []string{SevInfo, SevWarning, SevCritical} }

// ObjectiveKinds are the kinds of an objective that are judged.
func ObjectiveKinds() []string { return []string{ObjFreshness, ObjFillRate, ObjValidity, ObjVolume} }

// ObjectiveTargetKinds says which kinds of target an objective of the kind can be about.
func ObjectiveTargetKinds(kind string) []string {
	return slices.Clone(objectiveTargets[kind])
}

var objectiveTargets = map[string][]string{ObjFreshness: {ResFeed, ResObjectType, ResAttribute}, ObjFillRate: {ResObjectType, ResAttribute}, ObjValidity: {ResFeed}, ObjVolume: {ResFeed}}

// ParseSpan reads a span of time: a Go duration ("90m", "36h") or a number of days ("7d").
func ParseSpan(s string) (time.Duration, error) {
	if strings.HasSuffix(s, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || n < 1 || n > 3650 {
			return 0, fmt.Errorf("%q is not a number of days", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%q is not a span of time such as 90m, 36h or 7d", s)
	}
	return d, nil
}

// ParseObjective reads the body of an objective item: strictly (no field that is not named here), then by its kind.
func ParseObjective(body []byte) (Objective, []Problem) {
	var doc ObjectiveDoc
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		ptr, reason, params := kernel.DecodeProblem(err)
		code := map[string]string{"unknown_field": CodeUnknownField, "type": CodeFieldType}[reason]
		if code == "" {
			code = CodeBody
		}
		return Objective{}, []Problem{{Pointer: ptr, Code: code, Params: params, Message: "the body is not the document of an objective: " + err.Error()}}
	}
	return doc.Normalize()
}

// Normalize checks the document and fills the defaults.
func (d ObjectiveDoc) Normalize() (Objective, []Problem) {
	o := Objective{ObjectiveDoc: d, PeriodSpan: DefaultPeriod, MissAllowed: DefaultAllowedMiss}
	var ps problems
	if !SafeText(d.ID) {
		ps.bad("/id", CodeID, nil, "the id is a plain name: letters, digits and _ . : / # @ + -")
	}
	if !SafeText(d.Target.ID) {
		ps.bad("/target/id", CodeTargetID, nil, "the target names a feed, a type or an attribute by its id")
	}
	o.normalizeSeverity(&ps)
	o.normalizePeriod(&ps)
	o.normalizeKind(&ps)
	o.normalizeThreshold(&ps)
	return o, ps
}

// problems are what is wrong with a document, in the order found.
type problems []Problem

func (ps *problems) bad(ptr, code string, params map[string]any, msg string) {
	*ps = append(*ps, Problem{Pointer: ptr, Code: code, Params: params, Message: msg})
}

func (o *Objective) normalizeSeverity(ps *problems) {
	switch o.Severity {
	case "":
		o.Severity = SevWarning
	case SevInfo, SevWarning, SevCritical:
	default:
		ps.bad("/severity", CodeSeverity, map[string]any{"allowed": ObjectiveSeverities()}, "the severity is info, warning or critical")
	}
}

// normalizePeriod reads the period and the share that may miss, with the defaults for what is not given.
func (o *Objective) normalizePeriod(ps *problems) {
	if o.Period != "" {
		if span, err := ParseSpan(o.Period); err != nil || span < time.Hour || span > 366*24*time.Hour {
			ps.bad("/period", CodePeriod, map[string]any{"min": "1h", "max": "366d"}, "the period is a span from 1h to 366d")
		} else {
			o.PeriodSpan = span
		}
	}
	if m := o.AllowedMiss; m != nil {
		if *m < 0 || *m >= 1 || math.IsNaN(*m) {
			ps.bad("/allowed_miss", CodeAllowedMiss, map[string]any{"min": 0, "max_exclusive": 1}, "the share that may miss is from 0 up to, not including, 1")
		} else {
			o.MissAllowed = *m
		}
	}
}

// normalizeKind checks that the kind is one that is judged and that its target is of a kind it can be about.
func (o *Objective) normalizeKind(ps *problems) {
	allowed, known := objectiveTargets[o.Kind]
	switch {
	case !known:
		ps.bad("/kind", CodeKind, map[string]any{"allowed": ObjectiveKinds()}, "the kind is freshness, fill_rate, validity or volume (competency_fill, latency, lag, on_time_ratio and error_ratio are not judged yet)")
	case !contains(allowed, o.Target.Kind):
		ps.bad("/target/kind", CodeTargetKind, map[string]any{"kind": o.Kind, "allowed": allowed}, "a "+o.Kind+" objective is about "+strings.Join(allowed, ", "))
	}
}

// normalizeThreshold checks the threshold against what the kind gives, and reads the age a freshness objective allows.
func (o *Objective) normalizeThreshold(ps *problems) {
	t := o.Threshold
	switch o.Kind {
	case ObjFreshness:
		o.normalizeWithin(ps)
	case ObjFillRate:
		if !shareThreshold(t.Min, t.Max, t.Within) {
			ps.bad("/threshold/min", CodeFillRate, map[string]any{"min": 0, "max": 1}, "a fill_rate objective gives min, the share of objects that have a value, from 0 to 1")
		}
	case ObjValidity:
		if !shareThreshold(t.Max, t.Min, t.Within) {
			ps.bad("/threshold/max", CodeValidity, map[string]any{"min": 0, "max": 1}, "a validity objective gives max, the share of records that may be a problem, from 0 to 1")
		}
	case ObjVolume:
		if !volumeThreshold(t) {
			ps.bad("/threshold", CodeVolume, nil, "a volume objective gives min and max, the records a run receives, with min not above max")
		}
	}
}

// normalizeWithin reads the age a freshness objective allows; it gives nothing else.
func (o *Objective) normalizeWithin(ps *problems) {
	t := o.Threshold
	span, err := ParseSpan(t.Within)
	if t.Within == "" || err != nil || span < time.Minute || span > 366*24*time.Hour {
		ps.bad("/threshold/within", CodeWithin, map[string]any{"min": "1m", "max": "366d"}, "a freshness objective gives the age it may reach as a span from 1m to 366d")
	}
	o.Within = span
	if t.Min != nil || t.Max != nil {
		ps.bad("/threshold", CodeThresholdOnly, nil, "a freshness objective has within only")
	}
}

// shareThreshold says whether the threshold is the one share the kind gives, from 0 to 1, and nothing else.
func shareThreshold(share, other *float64, within string) bool {
	return share != nil && *share >= 0 && *share <= 1 && within == "" && other == nil
}

// volumeThreshold says whether the threshold gives a min or a max or both, not below 0, with min not above max.
func volumeThreshold(t Threshold) bool {
	if t.Within != "" || t.Min == nil && t.Max == nil {
		return false
	}
	if t.Min != nil && *t.Min < 0 || t.Max != nil && *t.Max < 0 {
		return false
	}
	return t.Min == nil || t.Max == nil || *t.Min <= *t.Max
}

// Status is where an objective stands over its period: the judgements counted, the miss ratio (misses over the judgements that were known), the share of
// the judgements that were unknown, and what is left of the allowed misses. State is healthy, degraded or unknown (no known judgement).
type Status struct {
	Objective    Objective  `json:"-"`
	Met          int        `json:"met"`
	Missed       int        `json:"missed"`
	Unknown      int        `json:"unknown"`
	MissRatio    float64    `json:"miss_ratio"`
	UnknownShare float64    `json:"unknown_share"`
	BudgetLeft   float64    `json:"budget_left"`
	State        string     `json:"state"`
	Latest       *Judgement `json:"latest"`
}

// StatusOf counts the judgements of an objective that are in its period.
func StatusOf(o Objective, js []Judgement, now time.Time) Status {
	st := Status{Objective: o, State: Unknown, BudgetLeft: o.MissAllowed}
	from := now.Add(-o.PeriodSpan)
	for i := range js {
		j := js[i]
		if j.Objective != o.ID || j.At.Before(from) || j.At.After(now) {
			continue
		}
		switch j.Outcome {
		case Met:
			st.Met++
		case Missed:
			st.Missed++
		default:
			st.Unknown++
		}
		jc := j
		if st.Latest == nil || !j.At.Before(st.Latest.At) {
			st.Latest = &jc
		}
	}
	if total := st.Met + st.Missed + st.Unknown; total > 0 {
		st.UnknownShare = float64(st.Unknown) / float64(total)
	}
	if known := st.Met + st.Missed; known > 0 {
		st.MissRatio = float64(st.Missed) / float64(known)
		st.BudgetLeft = o.MissAllowed - st.MissRatio
		st.State = Healthy
		if st.MissRatio > o.MissAllowed {
			st.State = Degraded
		}
	}
	return st
}

// SortObjectives orders objectives by id.
func SortObjectives(list []Objective) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].ID < list[j].ID })
}
