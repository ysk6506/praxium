package query

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The verdicts of an expectation (REQ-226, ADR-0199 decision 4).
const (
	// VerdictConfirmed: a value observed at or after the reference time is the expected one.
	VerdictConfirmed = "confirmed"
	// VerdictNotYet: the source has not been seen to observe the attribute since the reference time, so the value says nothing yet.
	VerdictNotYet = "not_yet"
	// VerdictContradicted: a value observed at or after the reference time is another one.
	VerdictContradicted = "contradicted"
	// VerdictUnverifiable: observation cannot answer: there is no value, it is not an observed one, or it is hidden from the reader.
	VerdictUnverifiable = "unverifiable"
)

// The reasons that go with a verdict that is not a plain yes or no.
const (
	ReasonNoValue          = "no_value"
	ReasonNotObserved      = "not_observed"
	ReasonGradeUnknown     = "grade_unknown"
	ReasonMasked           = "masked"
	ReasonNoObservedTime   = "no_observation_time"
	ReasonNotObservedSince = "not_observed_since"
)

// ExpectInput is the input of expect: an object, the values it is expected to have by attribute name, and the time before which an
// observation does not count (what a change was made at). View must be as_observed or empty: only what a source observed confirms.
type ExpectInput struct {
	Common
	ObjectID   string
	Identifier *IdentifierFilter
	Expected   map[string]any
	// Since is an RFC 3339 time; empty counts every observation.
	Since string
}

// ExpectResult is the verdict of one attribute. Observed is left out when the value is hidden from the reader or there is none.
type ExpectResult struct {
	Attribute  string `json:"attribute"`
	Verdict    string `json:"verdict"`
	Expected   any    `json:"expected"`
	Observed   any    `json:"observed,omitempty"`
	ObservedAt string `json:"observed_at,omitempty"`
	Basis      string `json:"basis,omitempty"`
	Grade      string `json:"grade,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// ExpectData is the body of the answer of expect. Verdict is the one of the whole: contradicted when any attribute is, else unverifiable
// when any is (waiting does not help it), else not_yet when any is, else confirmed.
type ExpectData struct {
	Object  ObjectRef      `json:"object"`
	Since   string         `json:"since,omitempty"`
	Verdict string         `json:"verdict"`
	Counts  map[string]int `json:"counts"`
	Results []ExpectResult `json:"results"`
	// ResolvedFrom is the id that was asked when it is the old id of an object that was merged into the one answered (get has the same field).
	ResolvedFrom string `json:"resolved_from,omitempty"`
}

// Expect answers expect: for each expected attribute, whether what the sources observed confirms it.
func (e *Engine) Expect(ctx context.Context, in ExpectInput, f ReadFilter) (Answer[ExpectData], error) {
	var zero Answer[ExpectData]
	since, err := expectSince(in)
	if err != nil {
		return zero, err
	}
	r, err := e.open(ctx, in.Common, "expect", f)
	if err != nil {
		return zero, err
	}
	id, err := e.resolveObject(ctx, r, GetInput{ObjectID: in.ObjectID, Identifier: in.Identifier})
	if err != nil {
		return zero, err
	}
	v, asked, err := e.objectOrSurvivor(ctx, r, id)
	if err != nil {
		return zero, err
	}
	if !v.ok || !v.dec.Visible {
		return zero, kernel.Errorf(CodeObjectNotFound, "no object %s", id)
	}
	info := e.types.byNo[v.row.TypeNo]
	names, err := expectedNames(info, in.Expected)
	if err != nil {
		return zero, err
	}
	attrs, err := e.attributes(ctx, r, info, v, nil)
	if err != nil {
		return zero, err
	}
	byName := map[string]AttributeValue{}
	for _, a := range attrs {
		byName[a.Name] = a
	}
	data := ExpectData{Object: e.objectHead(v).Object, Since: in.Since, Counts: map[string]int{}, Results: []ExpectResult{}, ResolvedFrom: asked}
	for _, name := range names {
		res := judgeExpectation(info.byName[name], in.Expected[name], byName, since)
		data.Counts[res.Verdict]++
		data.Results = append(data.Results, res)
	}
	data.Verdict = overallVerdict(data.Counts)
	env, err := e.envelope(ctx, r, ResultComplete{Total: len(names), Returned: len(names)})
	if err != nil {
		return zero, err
	}
	return Answer[ExpectData]{Meta: env, Data: data}, nil
}

// expectSince checks the input of expect that needs no read and gives the reference time (zero when there is none).
func expectSince(in ExpectInput) (time.Time, error) {
	if len(in.Expected) == 0 {
		return time.Time{}, inputf("expected", "give at least one attribute and the value it is expected to have")
	}
	if in.View != "" && in.View != ViewAsObserved {
		return time.Time{}, inputf("view", "expect is answered from what was observed: view %q is not as_observed", in.View)
	}
	if in.Since == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, in.Since)
	if err != nil {
		return time.Time{}, inputf("since", "since %q is not a time in RFC 3339", in.Since)
	}
	return t, nil
}

// expectedNames are the expected attributes in name order; one that the type does not have is an input error.
func expectedNames(info *typeInfo, expected map[string]any) ([]string, error) {
	names := make([]string, 0, len(expected))
	for name := range expected {
		if _, ok := info.byName[name]; !ok {
			return nil, inputf("expected."+name, "the type %s has no attribute %q", info.typ.Name, name)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// judgeExpectation is the verdict of one attribute: only a value that a source observed counts, and only one observed since the reference
// time. The value of the answer is the one the reader could read.
func judgeExpectation(p model.Property, want any, have map[string]AttributeValue, since time.Time) ExpectResult {
	res := ExpectResult{Attribute: p.Name, Expected: want}
	unverifiable := func(reason string) ExpectResult {
		res.Verdict, res.Reason = VerdictUnverifiable, reason
		return res
	}
	a, ok := have[p.Name]
	if !ok {
		return unverifiable(ReasonNoValue)
	}
	if a.Masked {
		return unverifiable(ReasonMasked)
	}
	res.Basis, res.Grade, res.Observed = a.Basis, a.Grade, a.Value
	if a.Freshness != nil {
		res.ObservedAt = a.Freshness.ObservedAt
	}
	switch {
	case model.Basis(a.Basis) != model.BasisObserved:
		res.Observed = nil
		return unverifiable(ReasonNotObserved)
	case model.Grade(a.Grade) == model.GradeUnknown:
		res.Observed = nil
		return unverifiable(ReasonGradeUnknown)
	case res.ObservedAt == "":
		return unverifiable(ReasonNoObservedTime)
	}
	if t, _ := time.Parse(time.RFC3339, res.ObservedAt); t.Before(since) {
		res.Verdict, res.Reason = VerdictNotYet, ReasonNotObservedSince
		return res
	}
	if sameValue(want, a.Value) {
		res.Verdict = VerdictConfirmed
	} else {
		res.Verdict = VerdictContradicted
	}
	return res
}

func overallVerdict(counts map[string]int) string {
	for _, v := range []string{VerdictContradicted, VerdictUnverifiable, VerdictNotYet} {
		if counts[v] > 0 {
			return v
		}
	}
	return VerdictConfirmed
}

// sameValue compares an expected value with a stored one as the JSON of both says it, so 3 and 3.0 are one number and the types do not
// have to agree on the integer kind that holds it.
func sameValue(a, b any) bool {
	norm := func(v any) any {
		raw, err := json.Marshal(v)
		if err != nil {
			return v
		}
		var out any
		if json.Unmarshal(raw, &out) != nil {
			return v
		}
		return out
	}
	return reflect.DeepEqual(norm(a), norm(b))
}
