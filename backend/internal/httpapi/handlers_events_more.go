package httpapi

import (
	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// Whom the events of ADR-0224 are for. The KG and the source of an event are judged first, for every kind (ADR-0213 decision 2, handlers_events.go); what is
// here is what each kind adds. The rule of the three is the one of the change of a KG with no count: a thing that says "something moved" or "this many" in a
// KG is told only to a caller that reads the whole KG, because for a caller that reads a part of it the word itself says something of what it may not read.
//
//   - the runs, started and at a stage: for whoever reads the run (the source scope and the KG), as the run itself is;
//   - the progress of a run, a number of rows, and the sealing of a version: for a caller that reads the whole KG;
//   - the health of a resource and the series of metrics that moved: for a caller that sees the resource (the same sight as the health and the metrics
//     routes), and the series are cut to those it sees;
//   - the end of a trial ingest, for the person who started it only (ADR-0245);
//   - the proposals and the sets of the definitions: for a caller that reads the definitions whole. The routes of the proposals do not cut them by scope,
//     but an event is pushed to everyone who listens, so it keeps to the callers whose grants name no member (source, type, mapping) to narrow them.

// seeMore judges the kinds of ADR-0224. handled is false for any other kind.
func (s seeing) seeMore(ev events.Event) (shown events.Event, handled, ok bool) {
	switch ev.Kind {
	case events.KindRunStarted, events.KindRunStage:
		return ev, true, true
	case events.KindRunProgress, events.KindVersionSealed:
		return ev, true, s.readsWholeKG(ev.KG)
	case events.KindTrialEnded:
		who, _ := ev.Data["created_by"].(string)
		return ev, true, who != "" && who == s.subject.ID
	case events.KindProposalState, events.KindDefinitionMerged:
		return ev, true, s.readsDefinitionsWhole()
	case events.KindHealthChanged:
		return ev, true, s.healthSeen(ev)
	case events.KindMetricsChanged:
		shown, ok = s.metricsSeen(ev)
		return shown, true, ok
	}
	return ev, false, false
}

// readsWholeKG says whether the caller reads every object of the KG (the filter of its grants is exact there).
func (s seeing) readsWholeKG(kg string) bool {
	filter, problem := s.c.v().read.ReadFilter(s.c.r.Context(), kgread.Request{Subject: s.subject, KG: kg})
	return problem == nil && filter != nil && filter.Exact()
}

// readsDefinitionsWhole says whether none of the grants of the caller narrows what it reads of the definitions to some sources, types or mappings.
func (s seeing) readsDefinitionsWhole() bool {
	if s.c.s.grants == nil {
		return true
	}
	grants, err := s.c.s.grants.GrantsOf(s.c.r.Context(), s.subject.ID)
	if err != nil {
		return false // grants that cannot be read show nothing (ADR-0194)
	}
	return access.StandingOf(grants, s.subject.Roles, s.c.s.clock.Now()).CoversWhole(access.RolesFor(access.AbilityReadDefinitions))
}

// healthSeen says whether the caller sees the resource whose health changed.
func (s seeing) healthSeen(ev events.Event) bool {
	kind, _ := ev.Data["resource_kind"].(string)
	id, _ := ev.Data["resource_id"].(string)
	sight, ok := s.c.v().read.ObserveSight(s.c.r.Context(), s.subject, ev.KG)
	return ok && sight.Sees(kind, id)
}

// metricsSeen is the event of the metrics that moved as the caller may read them: the series it reads the points of (the judgement of the read of the
// signals) stay, and an event that is left with none is not for it. A caller that reads everything gets the event as it is.
func (s seeing) metricsSeen(ev events.Event) (events.Event, bool) {
	series, _ := ev.Data["series"].([]events.MetricRef)
	sight, ok := s.c.v().read.ObserveSight(s.c.r.Context(), s.subject, ev.KG)
	if !ok || len(series) == 0 {
		return ev, false
	}
	kept := make([]events.MetricRef, 0, len(series))
	for _, m := range series {
		if sight.Point(m.Metric, m.ResourceKind, m.ResourceID) {
			kept = append(kept, m)
		}
	}
	if len(kept) == 0 {
		return ev, false
	}
	if len(kept) == len(series) {
		return ev, true
	}
	data := make(map[string]any, len(ev.Data))
	for name, v := range ev.Data {
		data[name] = v
	}
	data["series"] = kept
	ev.Data = data
	return ev, true
}
