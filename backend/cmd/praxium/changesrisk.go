package main

import (
	"context"
	"fmt"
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
		var graph *lineage.Graph
		graphErr := error(nil)
		reach := func(id string) proposalcheck.Reach {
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
			imp, err := graph.WhatDepends(lineage.Target{Kind: lineage.TargetItem, ItemID: id}, lineage.ActionModify)
			if err != nil {
				return proposalcheck.Reach{}
			}
			var r proposalcheck.Reach
			for _, t := range imp.Types {
				r.Types = append(r.Types, t.Name)
			}
			for _, t := range imp.LinkTypes {
				r.Types = append(r.Types, t.Name)
			}
			for _, d := range imp.Depends {
				r.Dependents = append(r.Dependents, d.ItemID)
			}
			sort.Strings(r.Types)
			return r
		}
		risk := proposalcheck.Assess(proposalcheck.Input{
			Entries: entries,
			Base:    func(id string) (definitions.ResolvedItem, bool) { it, ok := byID[id]; return it, ok },
			Reach:   reach,
		})
		return risk, nil
	}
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
