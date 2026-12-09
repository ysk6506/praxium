package main

import (
	"bytes"
	"context"
	"flag"
	"os"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// changesDesk gives the routes that change the definitions (ADR-0175) the definitions of the data folder, one request at a time:
// a read opens the folder for reading, a change takes the lock of the folder as the commands do (so a command or another server
// that holds it makes the request answer that the definitions are not available now), and both put the checks of the commands
// behind the routes: the check of a merged set, the scope of an approval and the impact of a revert. The server follows the new
// head by its own following (ADR-0162).
type changesDesk struct {
	dir string
	d   deps
	// records is where the candidate KG of a dry run reads the stored records from (ADR-0195); nil, or one that has none, computes no candidate.
	records *recordsHolder
}

var _ httpapi.DefinitionChangesSource = changesDesk{}

// Open implements httpapi.DefinitionChangesSource.
func (k changesDesk) Open(ctx context.Context, write bool) (*httpapi.DefinitionChanges, func(), error) {
	release := func() {}
	if !write {
		if _, err := os.Stat(k.dir); err != nil { // nothing was ever stored: an empty store to read
			svc, err := definitions.New(definitions.Config{Store: definitions.NewMemoryStore(), Clock: k.d.clock, IDs: k.d.ids})
			return &httpapi.DefinitionChanges{Svc: svc}, release, err
		}
	} else {
		disk, err := openDefinitionsDisk(k.dir, false)
		if err != nil {
			return nil, nil, err
		}
		unlock, err := disk.Lock()
		if err != nil {
			return nil, nil, err
		}
		release = func() { _ = unlock() }
	}
	st, err := openModelState(k.dir, !write, k.d)
	if err != nil {
		release()
		return nil, nil, err
	}
	ch := &httpapi.DefinitionChanges{Svc: st.svc, Check: setCheck{st: st}.mergeCheck(), Belongs: belongingWith(ctx, st),
		Baseline: func() string { return st.std.Hash().String() }, Assess: assessOf(st), Candidate: candidateOf(st, k.records.records), Broken: brokenOf(st),
		Merged: firstApplyOf(st, k.records.firstApply(), k.d.clock)}
	if write {
		hist, err := readDefHistory(ctx, st)
		if err != nil {
			release()
			return nil, nil, err
		}
		ch.Impact = impactOf(st)
		ch.Adjust = revertAdjust(st, hist, revertScopeAll, nil)
	}
	return ch, release, nil
}

// belongingOf is what an item belongs to for the scope of its approval (ADR-0012 decision 7): an organization property to the
// type it adds to, and it is of the organization standard; a source to itself; a mapping to its own name.
func belongingOf(e definitions.BranchEntry) definitions.Belonging {
	switch e.Kind {
	case model.OverlayKind:
		target := e.Name
		if len(e.ItemID) > 3 && e.ItemID[:3] == "ov." {
			target = e.ItemID[3:]
		}
		return definitions.Belonging{OrgStandard: true, Scopes: []definitions.ScopeRef{{Kind: "type", ID: target}}}
	case ingest.ItemKindSource:
		return definitions.Belonging{Scopes: []definitions.ScopeRef{{Kind: "source", ID: e.Name}}}
	case ingest.ItemKindMapping:
		return definitions.Belonging{Scopes: []definitions.ScopeRef{{Kind: "mapping", ID: e.Name}}, LowersSensitivity: ingest.MappingLowersSensitivity(e.Body)}
	case definitions.KindSavedQuery:
		return definitions.Belonging{Scopes: []definitions.ScopeRef{{Kind: "query", ID: e.Name}}}
	case definitions.KindEdgeDefinition:
		return definitions.Belonging{Scopes: []definitions.ScopeRef{{Kind: "edge", ID: e.Name}}}
	case definitions.KindObjective:
		return definitions.Belonging{Scopes: []definitions.ScopeRef{{Kind: "objective", ID: e.Name}}}
	}
	return definitions.Belonging{}
}

// belongingWith is belongingOf with the sources a mapping reads: a mapping belongs to the sources of the datasets it reads as well, so
// the approver of it holds the scope of those sources (REQ-221). The sources are the ones of the head; a mapping that reads a dataset
// no source of the head has belongs to its own name only.
func belongingWith(ctx context.Context, st *modelState) func(definitions.BranchEntry) definitions.Belonging {
	var owners map[string][]string // dataset id -> names of the sources of the head that define it
	return func(e definitions.BranchEntry) definitions.Belonging {
		bel := belongingOf(e)
		if e.Kind != ingest.ItemKindMapping || e.Op == definitions.OpRemove {
			return bel
		}
		if owners == nil {
			owners = datasetOwners(ctx, st)
		}
		m, err := ingest.ParseMapping(bytes.NewReader(e.Body))
		if err != nil {
			return bel
		}
		var read []string
		for _, f := range m.Feeds {
			read = append(read, f.Dataset)
		}
		for _, r := range m.Refinements {
			read = append(read, r.Input)
		}
		seen := map[string]bool{}
		for _, dataset := range read {
			for _, src := range owners[dataset] {
				if !seen[src] {
					seen[src] = true
					bel.Scopes = append(bel.Scopes, definitions.ScopeRef{Kind: "source", ID: src})
				}
			}
		}
		return bel
	}
}

// datasetOwners names, for each dataset id, the sources of the head that define it.
func datasetOwners(ctx context.Context, st *modelState) map[string][]string {
	owners := map[string][]string{}
	if st == nil || st.svc == nil || !st.hasHead {
		return owners
	}
	items, err := st.svc.SetItems(ctx, st.head.No)
	if err != nil {
		return owners
	}
	docs, err := ingestionOf(items)
	if err != nil {
		return owners
	}
	for name, src := range docs.sources {
		for _, d := range src.Datasets {
			owners[d.ID] = append(owners[d.ID], name)
		}
	}
	return owners
}

// impactOf finds what a revert would break: the set it would make is judged by the check of a merge (the model it makes, the
// breaking changes against the head, the sources and mappings that no longer compile), and each problem is one thing in use.
func impactOf(st *modelState) definitions.ImpactFunc {
	return func(ctx context.Context, head []definitions.ResolvedItem, entries []definitions.BranchEntry) []definitions.Impact {
		laid, _, err := layOn(head, entryChanges(entries))
		if err != nil {
			return []definitions.Impact{{Code: "revert_invalid", Message: errText(err)}}
		}
		var out []definitions.Impact
		for _, p := range problemsOf(setCheck{st: st}.judge(ctx, laid)) {
			out = append(out, definitions.Impact{ItemID: p.ItemID, Code: p.Code, Message: p.Message})
		}
		return out
	}
}

// serverSoloFlag is -solo-approval of the server: the public setting solo_approval (REQ-236).
func serverSoloFlag(fs *flag.FlagSet, on *bool) {
	fs.BoolVar(on, "solo-approval", false, "an author may approve their own changes of the definitions, as a test deployment of one person needs; "+
		"every such approval is marked in the audit and the readiness probe warns (default off)")
}

// changesFor is the source of the routes that change the definitions: they need the data folder of the definitions; nil without one.
func changesFor(o serveOptions, d wiring, records *recordsHolder) httpapi.DefinitionChangesSource {
	if dir := modelFolder(o); dir != "" {
		return changesDesk{dir: dir, d: deps{clock: d.clock, ids: d.ids}, records: records}
	}
	return nil
}
