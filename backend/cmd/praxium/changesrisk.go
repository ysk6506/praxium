package main

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/lineage"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// assessOf grades the entries of a branch on the head of the folder (ADR-0187): the old content of an item comes from the head, and what
// a change reaches among the definitions from the lineage of the head. The lineage is built only when an entry changes or removes a
// source or a mapping, because only those reach other definitions.
func assessOf(st *modelState) func(context.Context, []definitions.BranchEntry) (proposalcheck.Risk, error) {
	return func(ctx context.Context, entries []definitions.BranchEntry) (proposalcheck.Risk, error) {
		var head []definitions.ResolvedItem
		if st.svc != nil && st.hasHead {
			var err error
			if head, err = st.svc.SetItems(ctx, st.head.No); err != nil {
				return proposalcheck.Risk{}, err
			}
		}
		byID := make(map[string]definitions.ResolvedItem, len(head))
		for _, it := range head {
			byID[it.ItemID] = it
		}
		reach := lineageReach(ctx, st, head, byID)
		return proposalcheck.Assess(proposalcheck.Input{
			Entries: entries,
			Base:    func(id string) (definitions.ResolvedItem, bool) { it, ok := byID[id]; return it, ok },
			Reach:   reach,
		}), nil
	}
}

// lineageReach gives what a change of an item of the head reaches, from a lineage that is built when the first source or mapping asks.
func lineageReach(ctx context.Context, st *modelState, head []definitions.ResolvedItem, byID map[string]definitions.ResolvedItem) func(string) proposalcheck.Reach {
	var graph *lineage.Graph
	var graphErr error
	return func(id string) proposalcheck.Reach {
		it, ok := byID[id]
		if !ok || (it.Kind != ingest.ItemKindSource && it.Kind != ingest.ItemKindMapping) {
			return proposalcheck.Reach{}
		}
		if graph == nil && graphErr == nil {
			graph, graphErr = lineageOfHead(ctx, st, head)
		}
		if graphErr != nil {
			return proposalcheck.Reach{}
		}
		return reachOfItem(graph, id)
	}
}

// isMonitorKind says whether an item kind is an objective or a rule of the alerts.
func isMonitorKind(kind string) bool {
	return kind == definitions.KindObjective || kind == definitions.KindAlertRule
}

// reachOfItem is what a change of an item reaches in the lineage: the types, the items that depend on it (the saved queries, the edge definitions and the
// objectives and rules are told apart and not counted towards the wide reach), and what its removal would leave an objective or a rule about nothing.
func reachOfItem(graph *lineage.Graph, id string) proposalcheck.Reach {
	imp, err := graph.WhatDepends(lineage.Target{Kind: lineage.TargetItem, ItemID: id}, lineage.ActionModify)
	if err != nil {
		return proposalcheck.Reach{}
	}
	var r proposalcheck.Reach
	for _, t := range append(slices.Clone(imp.Types), imp.LinkTypes...) {
		r.Types = append(r.Types, t.Name)
	}
	for _, d := range imp.Depends {
		switch {
		case isMonitorKind(d.Kind):
			r.Monitors = append(r.Monitors, d.ItemID) // shown with the reason, not counted towards the wide reach (ADR-0219)
		case d.Kind == definitions.KindSavedQuery || d.Kind == definitions.KindEdgeDefinition:
			r.Queries = append(r.Queries, d.ItemID) // shown with the reason, not counted towards the wide reach (ADR-0208)
		default:
			r.Dependents = append(r.Dependents, d.ItemID)
		}
	}
	// What the removal of the item takes away from an objective or a rule of the alerts is the thing it is about, which they are then left judging nothing of.
	if del, err := graph.WhatDepends(lineage.Target{Kind: lineage.TargetItem, ItemID: id}, lineage.ActionDelete); err == nil {
		for _, d := range del.Depends {
			if isMonitorKind(d.Kind) && d.Class == lineage.ClassWillBreak {
				r.Breaking = append(r.Breaking, d.ItemID)
			}
		}
	}
	sort.Strings(r.Queries)
	sort.Strings(r.Monitors)
	sort.Strings(r.Breaking)
	sort.Strings(r.Types)
	return r
}

// sampleTestProblems runs the sample tests of every mapping of the plans a merged set compiles to and says each failed test as a problem of
// the merge (REQ-171). The plans are the ones the check has just made, so the tests run on the set that would be merged.
func sampleTestProblems(plans []*ingest.Plan, itemOf func(mapping string) string) []definitions.Problem {
	var out []definitions.Problem
	for _, p := range plans {
		for _, r := range ingest.RunSampleTests(p, 0) {
			if r.Passed {
				continue
			}
			for _, f := range r.Failures {
				out = append(out, definitions.Problem{ItemID: itemOf(p.Mapping.ID), Code: "item_test_failed",
					Message: fmt.Sprintf("the test %s of the mapping %s failed: %s", r.Name, p.Mapping.ID, f)})
			}
		}
	}
	return out
}
