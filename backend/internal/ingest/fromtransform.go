package ingest

import (
	"sort"
	"strings"
)

// The transform of the values a step or a child takes from the step before (ADR-0251): the operations of a column's transform (ADR-0239), put
// on a name of from.values or parent.values, so that an id is taken out of a link before a path, a query or a body uses it.

// valueTransformProblem names the value a transform is given for and what is wrong with it.
type valueTransformProblem struct {
	name   string
	index  int
	reason string
}

// valueTransformProblems lists what is wrong with the transforms given for the names of values, in the order of the names: a name that values
// does not have, a list with no operation, and an operation that cannot be used.
func valueTransformProblems(values map[string]string, transforms map[string][]TransformStep) []valueTransformProblem {
	names := make([]string, 0, len(transforms))
	for n := range transforms {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []valueTransformProblem
	for _, n := range names {
		steps := transforms[n]
		if _, ok := values[n]; !ok {
			out = append(out, valueTransformProblem{name: n, index: -1, reason: "is a transform for a name that values does not have"})
			continue
		}
		if len(steps) == 0 {
			out = append(out, valueTransformProblem{name: n, index: -1, reason: "has no operation; leave the name out to take the value as it is"})
			continue
		}
		if i, reason := transformProblem(steps); reason != "" {
			out = append(out, valueTransformProblem{name: n, index: i, reason: reason})
		}
	}
	return out
}

// at is the pointer to the transform of the name: its list, and the operation that is wrong when it is one.
func (pr valueTransformProblem) at(base ...any) []any {
	base = append(base, pr.name)
	if pr.index >= 0 {
		base = append(base, pr.index)
	}
	return base
}

// checkTransforms checks the transforms of the values of a parent block (a step has its own check, with the place of the step).
func (p Parent) checkTransforms(c *collector, source string, d Dataset, at string) {
	for _, pr := range valueTransformProblems(p.Values, p.Transform) {
		c.add(ecAdParentInvalid, at+ptr(pr.at("parent", "transform")...), Params{"source": source, "dataset": d.ID, "field": "parent.transform." + clip(pr.name, idClipAt), "reason": pr.reason},
			"source %s, dataset %s: parent.transform.%s %s", source, d.ID, clip(pr.name, idClipAt), strings.TrimSpace(pr.reason))
	}
}
