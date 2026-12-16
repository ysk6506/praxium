package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/consumers"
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
	// grants is where the grade of a change of a scope key counts the grants that name it (ADR-0232); nil counts none.
	grants access.GrantStore
	// decisionsMerged is told when a merged proposal changed the exceptions of identity (ADR-0242), so that the job that applies them looks at the KGs soon; nil is none.
	decisionsMerged func()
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
		Baseline: func() string { return st.std.Hash().String() }, Assess: assessOf(st, k.grants, k.d.clock), Candidate: candidateOf(st, k.records.records), Broken: brokenOf(st),
		Merged: k.mergedHook(firstApplyOf(st, k.records.firstApply(), k.d.clock))}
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

// mergedHook adds to the hook of a merged proposal the wake of the job that applies the decisions about duplicates, for a proposal that changed an item of them.
func (k changesDesk) mergedHook(inner func(context.Context, httpapi.MergedProposal) error) func(context.Context, httpapi.MergedProposal) error {
	if k.decisionsMerged == nil {
		return inner
	}
	return func(ctx context.Context, m httpapi.MergedProposal) error {
		var err error
		if inner != nil {
			err = inner(ctx, m)
		}
		for _, e := range m.Entries {
			if e.Kind == definitions.KindIdentityExceptions {
				k.decisionsMerged()
				break
			}
		}
		return err
	}
}

// belongingOf is what an item belongs to for the scope of its approval (ADR-0012 decision 7): an organization property to the
// type it adds to, and it is of the organization standard; a source to itself; a mapping to its own name. A saved query and an edge definition belong to the
// types they read (belongingWith); where those are not known only an approver of the whole scope approves them.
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
	case definitions.KindSavedQuery, definitions.KindEdgeDefinition:
		// what it reads is not known from the entry alone (belongingWith reads it from the text of the query): until then only the whole scope covers it
		return definitions.Belonging{WholeScopeOnly: true}
	case definitions.KindAlertRule:
		return alertRuleBelonging(e.Body)
	case definitions.KindIdentityExceptions:
		// the decisions about the objects of a type are of the scope of the type (ADR-0242 decision 3)
		return definitions.Belonging{Scopes: []definitions.ScopeRef{{Kind: "type", ID: e.Name}}}
	case definitions.KindObjective:
		// an objective is about a feed, a type or an attribute and tells nothing of the types it reaches from the entry alone: only the whole scope covers it
		return definitions.Belonging{WholeScopeOnly: true}
	}
	return definitions.Belonging{}
}

// alertRuleBelonging is what a rule of the alerts belongs to (ADR-0013 decision 5): a rule that names the source or the type its root cause is is of that
// scope; one that names none, or a resource the scopes do not tell, only an approver of the whole scope approves.
func alertRuleBelonging(body []byte) definitions.Belonging {
	if rule, ps := alert.ParseRule(body); len(ps) == 0 && rule.Match.ResourceID != "" {
		switch rule.Match.ResourceKind {
		case "source":
			return definitions.Belonging{Scopes: []definitions.ScopeRef{{Kind: "source", ID: rule.Match.ResourceID}}}
		case "object_type":
			return definitions.Belonging{Scopes: []definitions.ScopeRef{{Kind: "type", ID: rule.Match.ResourceID}}}
		}
	}
	return definitions.Belonging{WholeScopeOnly: true}
}

// belongingWith is belongingOf with the sources a mapping reads: a mapping belongs to the sources of the datasets it reads as well, so
// the approver of it holds the scope of those sources (REQ-221). The sources are the ones of the head; a mapping that reads a dataset
// no source of the head has belongs to its own name only.
func belongingWith(ctx context.Context, st *modelState) func(definitions.BranchEntry) definitions.Belonging {
	var owners map[string][]string // dataset id -> names of the sources of the head that define it
	var reads *queryReads
	return func(e definitions.BranchEntry) definitions.Belonging {
		if e.Kind == "" { // a removal that a branch kept before its entries had the kind: the head knows what it was
			e = namedByHead(ctx, st, e)
		}
		bel := belongingOf(e)
		if bel.WholeScopeOnly {
			if reads == nil {
				reads = newQueryReads(ctx, st)
			}
			return reads.belonging(e)
		}
		if e.Kind != ingest.ItemKindMapping || e.Op == definitions.OpRemove {
			return bel
		}
		if owners == nil {
			owners = datasetOwners(ctx, st)
		}
		return withReadSources(bel, e, owners)
	}
}

// withReadSources adds to the belonging of a mapping the sources whose datasets its feeds, refinements and the inputs of their joins and unions
// read. A dataset named <source id>.<dataset id> (ADR-0205) names its source itself, so that the approver of a mapping that reads the datasets of
// another source needs the scope of that source as well (REQ-221); a name with no source is found by the sources of the head that define it.
func withReadSources(bel definitions.Belonging, e definitions.BranchEntry, owners map[string][]string) definitions.Belonging {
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
		for _, op := range r.Ops {
			read = append(read, op.With)
			read = append(read, op.Inputs...)
		}
	}
	seen := map[string]bool{}
	add := func(src string) {
		if !seen[src] {
			seen[src] = true
			bel.Scopes = append(bel.Scopes, definitions.ScopeRef{Kind: "source", ID: src})
		}
	}
	for _, dataset := range read {
		if dataset == "" {
			continue
		}
		if src, _, qualified := ingest.SplitDatasetRef(dataset); qualified {
			if src != "" {
				add(src)
			}
			continue
		}
		for _, src := range owners[dataset] {
			add(src)
		}
	}
	return bel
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
func changesFor(o serveOptions, d wiring, records *recordsHolder, grants access.GrantStore, dups *dupDesk) httpapi.DefinitionChangesSource {
	if dir := modelFolder(o); dir != "" {
		return changesDesk{dir: dir, d: deps{clock: d.clock, ids: d.ids}, records: records, grants: grants, decisionsMerged: dups.definitionsMerged}
	}
	return nil
}

// namedByHead gives an entry that has no kind (the removal an older branch kept) the kind and the name of the item of the head it removes.
func namedByHead(ctx context.Context, st *modelState, e definitions.BranchEntry) definitions.BranchEntry {
	if st == nil || st.svc == nil || !st.hasHead {
		return e
	}
	items, err := st.svc.SetItems(ctx, st.head.No)
	if err != nil {
		return e
	}
	for _, it := range items {
		if it.ItemID == e.ItemID {
			e.Kind, e.Name = it.Kind, it.Name
		}
	}
	return e
}

// queryReads tells which object types the saved queries and the edge definitions of a proposal read, from their text (ADR-0208): the scope of the approval of
// one is the scope of those types. What it reads is a reading of names and errs wide (consumers.StaticReads), so a scope is asked for that is the larger.
type queryReads struct {
	reg  *model.Registry
	head map[string]definitions.ResolvedItem
}

func newQueryReads(ctx context.Context, st *modelState) *queryReads {
	q := &queryReads{head: map[string]definitions.ResolvedItem{}}
	if st == nil {
		return q
	}
	if reg, errs := st.registry(); len(errs) == 0 {
		q.reg = reg
	} else {
		q.reg = st.std
	}
	if st.svc != nil && st.hasHead {
		if items, err := st.svc.SetItems(ctx, st.head.No); err == nil {
			for _, it := range items {
				q.head[it.ItemID] = it
			}
		}
	}
	return q
}

// belonging is the scope of the entry of a saved query or an edge definition: the types its text reads (a removal reads what the item of the head read), or,
// when no type is named, the whole scope alone.
func (q *queryReads) belonging(e definitions.BranchEntry) definitions.Belonging {
	body := e.Body
	if e.Op == definitions.OpRemove || len(body) == 0 {
		body = q.head[e.ItemID].Body
	}
	var doc struct {
		SQL string `json:"sql"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return definitions.Belonging{WholeScopeOnly: true}
	}
	var scopes []definitions.ScopeRef
	for _, r := range consumers.StaticReads(doc.SQL, q.reg) {
		scopes = append(scopes, definitions.ScopeRef{Kind: "type", ID: r.Type})
	}
	if len(scopes) == 0 {
		return definitions.Belonging{WholeScopeOnly: true}
	}
	return definitions.Belonging{Scopes: scopes}
}
