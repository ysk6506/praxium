package main

import (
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
	ch := &httpapi.DefinitionChanges{Svc: st.svc, Check: setCheck{st: st}.mergeCheck(), Belongs: belongingOf,
		Baseline: func() string { return st.std.Hash().String() }}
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
	}
	return definitions.Belonging{}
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
func changesFor(o serveOptions, d wiring) httpapi.DefinitionChangesSource {
	if dir := modelFolder(o); dir != "" {
		return changesDesk{dir: dir, d: deps{clock: d.clock, ids: d.ids}}
	}
	return nil
}
