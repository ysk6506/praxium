package main

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/consumers"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The candidate KG of a dry run on the head of the folder (ADR-0195): the plans of the head and the plans of the set a merge would make are computed from the
// records the KG main keeps, in the memory of the process. The records come from the record of the runs of the server; a server that has none (a store that
// is not PostgreSQL) computes no candidate and the dry run has the static grade alone.

// recordsHolder holds the reader of the stored records for the desk of the changes, which is made before the service of the runs is (the reader is
// set when the record of the runs is open). Its zero value reads nothing.
type recordsHolder struct {
	mu  sync.Mutex
	get func(ctx context.Context, kg graph.KGID, source, dataset string, limit int) (ingest.StoredRecords, error)
	kgs graph.Store
	// note writes the first applies of a set that was merged with a high grade (firstapply.go).
	note firstApplyNote
}

func (h *recordsHolder) set(kgs graph.Store, get func(ctx context.Context, kg graph.KGID, source, dataset string, limit int) (ingest.StoredRecords, error)) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.kgs, h.get = kgs, get
}

// records is the reader of the stored records of the KG main, or nil when the server has none.
func (h *recordsHolder) records() proposalcheck.Records {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.get == nil || h.kgs == nil {
		return nil
	}
	return mainRecords{kgs: h.kgs, get: h.get}
}

type mainRecords struct {
	kgs graph.Store
	get func(ctx context.Context, kg graph.KGID, source, dataset string, limit int) (ingest.StoredRecords, error)
}

// StoredRecords implements proposalcheck.Records over the KG main; a KG that is not made yet keeps no record.
func (m mainRecords) StoredRecords(ctx context.Context, source, dataset string, limit int) (ingest.StoredRecords, error) {
	kg, err := m.kgs.GetKG(ctx, graph.MainAlias)
	if err != nil {
		if kernel.CodeOf(err) == graph.CodeKGNotFound {
			return ingest.StoredRecords{}, nil
		}
		return ingest.StoredRecords{}, err
	}
	return m.get(ctx, kg.ID, source, dataset, limit)
}

// overlaid is the items of the head with the entries of a branch put over them: what a merge of the branch would make of the set, without the check.
func overlaid(head []definitions.ResolvedItem, entries []definitions.BranchEntry) []definitions.ResolvedItem {
	byID := map[string]definitions.ResolvedItem{}
	order := []string{}
	for _, it := range head {
		byID[it.ItemID] = it
		order = append(order, it.ItemID)
	}
	for _, e := range entries {
		if e.Op == definitions.OpRemove {
			delete(byID, e.ItemID)
			continue
		}
		if _, had := byID[e.ItemID]; !had {
			order = append(order, e.ItemID)
		}
		byID[e.ItemID] = definitions.ResolvedItem{ItemID: e.ItemID, Kind: e.Kind, Name: e.Name, SchemaVersion: e.SchemaVersion, Body: e.Body, ContentHash: e.ContentHash}
	}
	out := make([]definitions.ResolvedItem, 0, len(byID))
	seen := map[string]bool{}
	for _, id := range order {
		if it, ok := byID[id]; ok && !seen[id] {
			seen[id] = true
			out = append(out, it)
		}
	}
	return out
}

// candidateOf computes the candidate KG of the entries of a branch on the head. The head and the set after the entries are compiled as a merge compiles them;
// one that does not compile gives no candidate, and says so.
func candidateOf(st *modelState, records func() proposalcheck.Records) func(context.Context, []definitions.BranchEntry) proposalcheck.Candidate {
	return func(ctx context.Context, entries []definitions.BranchEntry) proposalcheck.Candidate {
		none := proposalcheck.NotComputed
		var head []definitions.ResolvedItem
		if st.svc != nil && st.hasHead {
			var err error
			if head, err = st.svc.SetItems(ctx, st.head.No); err != nil {
				return none(proposalcheck.ReasonReadFailed)
			}
		}
		rec := records()
		if rec == nil {
			return none(proposalcheck.ReasonNoRecords)
		}
		sc := setCheck{st: st}
		base, err := sc.compiled(ctx, head)
		if err != nil {
			return none(proposalcheck.ReasonDoesNotCompile)
		}
		next, err := sc.compiled(ctx, overlaid(head, entries))
		if err != nil {
			return none(proposalcheck.ReasonDoesNotCompile)
		}
		return proposalcheck.ComputeCandidate(ctx, proposalcheck.CandidateInput{Base: base, Next: next, Records: rec})
	}
}

// brokenOf finds the saved queries of the head that the entries may break (REQ-594).
func brokenOf(st *modelState) func(context.Context, []definitions.BranchEntry) []proposalcheck.BrokenQuery {
	return func(ctx context.Context, entries []definitions.BranchEntry) []proposalcheck.BrokenQuery {
		if st.svc == nil || !st.hasHead {
			return []proposalcheck.BrokenQuery{}
		}
		head, err := st.svc.SetItems(ctx, st.head.No)
		if err != nil {
			return []proposalcheck.BrokenQuery{}
		}
		byID := map[string]definitions.ResolvedItem{}
		var queries []proposalcheck.QueryRef
		var mappings []definitions.ResolvedItem
		for _, it := range head {
			byID[it.ItemID] = it
			if it.Kind == ingest.ItemKindMapping {
				mappings = append(mappings, it)
			}
			if it.Kind != definitions.KindSavedQuery {
				continue
			}
			var doc struct {
				ID  string `json:"id"`
				SQL string `json:"sql"`
			}
			if json.Unmarshal(it.Body, &doc) == nil {
				queries = append(queries, proposalcheck.QueryRef{ID: it.Name, SQL: doc.SQL})
			}
		}
		edge := func(id string) string { name, _ := pgschema.EdgeViewName(id); return name }
		return proposalcheck.BrokenQueriesOf(proposalcheck.BrokenInput{
			Entries: entries, Base: func(id string) (definitions.ResolvedItem, bool) { it, ok := byID[id]; return it, ok }, Queries: queries, EdgeView: edge,
			Mappings: mappings, TypeView: consumers.ViewName,
		})
	}
}
