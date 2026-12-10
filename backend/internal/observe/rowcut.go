package observe

import (
	"strings"

	"github.com/ysk6506/praxium/backend/internal/lineage"
)

// What a caller whose grants cut the rows of a type by object conditions (ADR-0204) may read of the observability (ADR-0203 decision 8). Every number of
// the health, the quality and the signals that is made over the rows of the KG, or over the records of a source that make them, would tell the caller
// how many objects there are that it may not read, so such a number is given only for what the caller reads whole: a resource none of whose types is cut.
// For the rest the number is not given (the series and the objectives are left out and say that something is hidden) or, where a caller names the
// resource, refused. The states and the closed reasons of the health, which are made of how the runs ended and not of the rows, are given as before.

// AggregateMetric says whether the metric counts rows or records: its values are numbers of objects, links or records, or shares of them.
func AggregateMetric(name string) bool {
	m, ok := MetricByName(name)
	if !ok {
		return true
	}
	switch m.Unit {
	case "records", "objects", "links", "problems":
		return true
	}
	switch name {
	case MAttributeFill, MGradeFact, MGradeAssumed, MGradeUnknown, MOrphanObjects:
		return true
	}
	return false
}

// AggregateObjective says whether the objective judges a number over rows or records: the fill rate of a type, the volume and the validity of a feed. A
// freshness objective judges the age of the runs.
func AggregateObjective(kind string) bool { return kind != ObjFreshness }

// aggregateCheck says whether the check of a health row is made of the rows or the records: no data, the records that do not add up, the expectations
// broken, and the objectives (which judge rows of the KG or records of a feed).
func aggregateCheck(name string) bool {
	switch name {
	case CheckNoData, CheckUnbalanced, CheckExpectation:
		return true
	}
	return strings.HasPrefix(name, CheckObjectivePrefix)
}

// AggregateCheck says whether the check of a health row is made of the rows or the records of what it is about (what a caller that is cut by rows is not told).
func AggregateCheck(name string) bool { return aggregateCheck(name) }

// RowCut says that the grants of the caller cut the rows of some type by object conditions.
func (s Scope) RowCut() bool { return s.rows }

// Narrow says that the caller does not read the whole KG: some type is hidden from it, or the rows of some type are. The numbers made over the rows or the
// records of what is made into several types are given to it only where it reads all of them (Counts, ADR-0220).
func (s Scope) Narrow() bool { return !s.whole }

// WithRows gives the scope the judgement of the rows: whole says, for the name of a type, whether every object of it is read. Without it a scope that is cut by
// rows reads no number.
func (s Scope) WithRows(whole func(typeName string) bool) Scope {
	s.rows, s.typeWhole = true, whole
	return s
}

// Counts says whether the caller may read the numbers made over the rows or the records of the resource. A caller that reads every type may whenever it
// sees the resource; any other caller (the grants by type, and those by object condition) only when it reads whole every type that the resource is or leads
// to: a dataset that makes a type the caller reads and another that it does not would give it the records of the other too (ADR-0220). The links, the KG and
// what leads to no type are not read by a caller that does not read everything.
func (s Scope) Counts(kind, id string, g *lineage.Graph) bool {
	if !s.Visible(kind, id, g) {
		return false
	}
	if s.whole {
		return true
	}
	switch kind {
	case ResObjectType:
		return s.typeIsWhole(id)
	case ResAttribute:
		typ, _, _ := strings.Cut(id, ".")
		return s.typeIsWhole(typ)
	case ResSource, ResDataset, ResFeed, ResPipeline:
		return s.downstreamWhole(kind, id, g)
	}
	return false
}

// typeIsWhole says that every object of the type is read: by the grants of its type alone it is whenever the type is seen, and where the grants cut rows
// the judgement of the rows says.
func (s Scope) typeIsWhole(name string) bool {
	if !s.rows {
		return s.SeesType(name)
	}
	return s.typeWhole != nil && s.typeWhole(name)
}

// downstreamWhole says that the resource leads to some type and that every type it leads to is read whole.
func (s Scope) downstreamWhole(kind, id string, g *lineage.Graph) bool {
	if g == nil {
		return false
	}
	start := NodeID(kind, id)
	if kind == ResPipeline {
		start = NodeID(ResSource, id)
	}
	found := false
	for _, d := range g.Reach(start, lineage.Down) {
		n, _ := g.Node(d)
		if n.Kind != lineage.NodeObjectType {
			continue
		}
		if !s.typeIsWhole(n.Name) {
			return false
		}
		found = true
	}
	return found
}

// withoutCounts is the row as a cut caller reads it when the resource has numbers it may not read: the checks made of rows or records are left out, and so are
// their names in the causes. The state stays what the runs made it.
func (h Health) withoutCounts() Health {
	checks := make([]Check, 0, len(h.Checks))
	for _, c := range h.Checks {
		if !aggregateCheck(c.Name) {
			checks = append(checks, c)
		}
	}
	h.Checks = checks
	h.Causes = causesWithoutCounts(h.Causes)
	return h
}

func causesWithoutCounts(in []CauseRef) []CauseRef {
	out := make([]CauseRef, len(in))
	for i, c := range in {
		if aggregateCheck(c.Check) {
			c.Check = ""
		}
		out[i] = c
	}
	return out
}
