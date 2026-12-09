package main

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The first apply of a set that was merged with a high risk grade (REQ-220, REQ-418, ADR-0195). When a proposal of grade R2 or R3 is merged, the sources its
// change reaches by the lineage are noted for the set; the first run of each of them waits for its review (the service of the runs asks the record). A source the
// change does not reach goes on with the new set as before (REQ-221).

// firstApplyNote writes the rows of a set; the server that has the record of the runs sets it (a server without one holds nothing, for it runs nothing).
type firstApplyNote func(ctx context.Context, setNo int64, sources []string, grade, proposalID string, at time.Time) error

// setFirstApply is what the record of runs gives the desk of the changes once it is open.
func (h *recordsHolder) setFirstApply(note firstApplyNote) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.note = note
}

func (h *recordsHolder) firstApply() firstApplyNote {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.note
}

// firstApplyOf is the hook of the merge: it notes the sources the proposal reaches when its grade is R2 or R3. A grade below that, or a set that reaches no
// source, notes nothing.
func firstApplyOf(st *modelState, note firstApplyNote, clock kernel.Clock) func(ctx context.Context, m httpapi.MergedProposal) error {
	if note == nil {
		return nil
	}
	return func(ctx context.Context, m httpapi.MergedProposal) error {
		if m.Grade != "R2" && m.Grade != "R3" {
			return nil
		}
		sources, err := reachedSources(ctx, st, m.Set.No, m.Entries)
		if err != nil || len(sources) == 0 {
			return err
		}
		return note(ctx, m.Set.No, sources, m.Grade, m.Proposal.ID, clock.Now())
	}
}

// reachedSources names the sources a change reaches by the lineage of the set it made: a source that changed, the source of a mapping that changed and the
// sources of the datasets the mapping reads, and the sources whose mappings give an object of a type whose organization properties changed. Items that are
// gone reach nothing: there is no run of a source that is gone to hold.
func reachedSources(ctx context.Context, st *modelState, setNo int64, entries []definitions.BranchEntry) ([]string, error) {
	items, err := st.svc.SetItems(ctx, setNo)
	if err != nil {
		return nil, err
	}
	plans, err := setCheck{st: st}.compiled(ctx, items)
	if err != nil {
		return nil, err
	}
	docs, err := ingestionOf(items)
	if err != nil {
		return nil, err
	}
	owners := sourcesOfDatasets(docs.sources)
	hit := map[string]bool{}
	for _, e := range entries {
		if e.Op == definitions.OpRemove {
			continue
		}
		switch e.Kind {
		case ingest.ItemKindSource:
			if _, ok := docs.sources[e.Name]; ok {
				hit[e.Name] = true
			}
		case ingest.ItemKindMapping:
			reachedByMapping(e.Name, plans, owners, hit)
		case model.OverlayKind:
			reachedByType(overlayTarget(e), plans, hit)
		}
	}
	out := make([]string, 0, len(hit))
	for src := range hit {
		out = append(out, src)
	}
	sort.Strings(out)
	return out, nil
}

// reachedByMapping adds the source of a mapping that changed and the sources of the datasets that mapping reads.
func reachedByMapping(mapping string, plans []*ingest.Plan, owners map[string][]string, hit map[string]bool) {
	for _, p := range plans {
		if p.Mapping.ID != mapping {
			continue
		}
		hit[p.Source.ID] = true
		for _, f := range p.Mapping.Feeds {
			for _, src := range owners[f.Dataset] {
				hit[src] = true
			}
		}
	}
}

// overlayTarget is the object type that an overlay entry is of.
func overlayTarget(e definitions.BranchEntry) string {
	if strings.HasPrefix(e.ItemID, "ov.") {
		return e.ItemID[3:]
	}
	return e.Name
}

// reachedByType adds the sources whose mappings give an object of the type.
func reachedByType(target string, plans []*ingest.Plan, hit map[string]bool) {
	for _, p := range plans {
		for _, f := range p.Mapping.Feeds {
			if f.ObjectType == target {
				hit[p.Source.ID] = true
			}
		}
	}
}

// sourcesOfDatasets names the sources that declare each dataset.
func sourcesOfDatasets(sources map[string]ingest.Source) map[string][]string {
	owners := map[string][]string{}
	for name, src := range sources {
		for _, d := range src.Datasets {
			owners[d.ID] = append(owners[d.ID], name)
		}
	}
	return owners
}
