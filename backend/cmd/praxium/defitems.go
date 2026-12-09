package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/filejournal"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The definition items of a server (REQ-438, REQ-496, source-editing.md 1.2): the sources and mappings of the definition store of the
// data folder, read as the server reads them, and stored as the command line stores them (praxium ingest import): by a one-shot
// proposal whose merge checks the whole set again. Before anything is written, every source and mapping of the store with the items of
// the change laid over it is compiled together, a value of a secret is refused, and the class of the change (ingest.ClassifyChange)
// says whether the caller needs run_sources too (REQ-439). The server holds no lock of the folder; a save takes it for its own length,
// as the commands do, and a command that holds it makes the save say so.

// itemsDesk is the service of the routes of the definition items (httpapi.DefinitionItems).
type itemsDesk struct {
	dir string
	d   deps
	// follow makes the server hold the set a save made (the following of its head); nil follows nothing.
	follow func(ctx context.Context)
	// mu keeps two saves of this server from meeting at the lock of the folder.
	mu sync.Mutex
}

var _ httpapi.DefinitionItems = (*itemsDesk)(nil)

// newItemsDesk makes the service of the definition items of the folder; f is the following of the server, which a save asks to follow
// the head it made (nil follows nothing).
func newItemsDesk(dir string, w wiring, f *following) *itemsDesk {
	s := &itemsDesk{dir: dir, d: w.deps}
	if f != nil {
		s.follow = func(ctx context.Context) { _, _ = f.followAfter(ctx, true) }
	}
	return s
}

// maxItemProblems is the most problems a check lists (ingest.MaxDefinitionErrors).
const maxItemProblems = ingest.MaxDefinitionErrors

// head reads the head of the folder and its items, with no lock; a folder that holds no definitions has no head.
func (s *itemsDesk) head(ctx context.Context) (st *modelState, items []definitions.ResolvedItem, err error) {
	if !definitionsExist(s.dir) {
		return nil, nil, nil
	}
	st, err = openModelState(s.dir, true, s.d)
	if err != nil {
		return nil, nil, err
	}
	if !st.hasHead {
		return st, nil, nil
	}
	items, err = st.svc.SetItems(ctx, st.head.No)
	return st, items, err
}

func isItemKind(kind string) bool {
	return kind == ingest.ItemKindSource || kind == ingest.ItemKindMapping
}

// infoOf is an item of the head as the list says it. A source says whether it is stopped; its document is not read further.
func infoOf(it definitions.ResolvedItem) httpapi.ItemInfo {
	info := httpapi.ItemInfo{ItemID: it.ItemID, Kind: it.Kind, Name: it.Name, Revision: it.RevNo, ContentHash: it.ContentHash}
	if it.Kind == ingest.ItemKindSource {
		var doc struct {
			Disabled bool `json:"disabled"`
		}
		_ = json.Unmarshal(it.Body, &doc)
		info.Disabled = &doc.Disabled
	}
	return info
}

// Items implements httpapi.DefinitionItems.
func (s *itemsDesk) Items(ctx context.Context) (httpapi.ItemList, error) {
	st, items, err := s.head(ctx)
	if err != nil {
		return httpapi.ItemList{}, err
	}
	out := httpapi.ItemList{Items: []httpapi.ItemInfo{}}
	if st == nil || !st.hasHead {
		std, err := standardState(s.d)
		if err != nil {
			return out, err
		}
		out.SetHash = std.std.Hash().String()
		return out, nil
	}
	hash, err := effectiveHash(st.std, st.head)
	if err != nil {
		return out, err
	}
	out.SetNo, out.SetHash = st.head.No, hash.String()
	for _, it := range items {
		if isItemKind(it.Kind) {
			out.Items = append(out.Items, infoOf(it))
		}
	}
	return out, nil
}

// Item implements httpapi.DefinitionItems.
func (s *itemsDesk) Item(ctx context.Context, id string) (httpapi.ItemDetail, error) {
	st, items, err := s.head(ctx)
	if err != nil {
		return httpapi.ItemDetail{}, err
	}
	for _, it := range items {
		if it.ItemID != id || !isItemKind(it.Kind) {
			continue
		}
		revs, err := st.svc.ItemHistory(ctx, id)
		if err != nil {
			return httpapi.ItemDetail{}, err
		}
		sort.Slice(revs, func(i, j int) bool { return revs[i].RevNo > revs[j].RevNo })
		out := httpapi.ItemDetail{ItemInfo: infoOf(it), SetNo: st.head.No, Body: it.Body}
		for _, r := range revs {
			out.History = append(out.History, httpapi.ItemRevision{Revision: r.RevNo, ContentHash: r.ContentHash, CreatedBy: r.CreatedBy, Message: r.Message,
				CreatedAt: r.CreatedAt, Current: r.RevNo == it.RevNo})
		}
		return out, nil
	}
	return httpapi.ItemDetail{}, &httpapi.ItemsMissing{Item: -1, ItemID: id}
}

// Check implements httpapi.DefinitionItems.
func (s *itemsDesk) Check(ctx context.Context, in httpapi.ItemsInput) (httpapi.ItemsVerdict, error) {
	st, _, err := s.head(ctx)
	if err != nil {
		return httpapi.ItemsVerdict{}, err
	}
	p, err := s.plan(ctx, st, in, true)
	if err != nil {
		return httpapi.ItemsVerdict{}, err
	}
	return httpapi.ItemsVerdict{Problems: p.problems(), Omitted: p.omitted, Items: p.verdicts}, nil
}

// lockedState takes the lock of the folder and reads the state under it; the function it gives lets the lock go.
func (s *itemsDesk) lockedState() (*modelState, func(), error) {
	disk, err := openDefinitionsDisk(s.dir, false)
	if err != nil {
		return nil, nil, err
	}
	unlock, err := disk.Lock()
	if err != nil {
		if kernel.CodeOf(err) == filejournal.CodeLocked {
			return nil, nil, &httpapi.ItemsBusy{Reason: "the definition store is in use by another praxium command; apply again in a moment"}
		}
		return nil, nil, err
	}
	st, err := openModelState(s.dir, false, s.d)
	if err != nil {
		_ = unlock()
		return nil, nil, err
	}
	return st, func() { _ = unlock() }, nil
}

// refusal is what keeps a plan from being stored, in the order a caller mends it: nil when nothing does.
func (p *itemPlan) refusal(who httpapi.ItemsWho) error {
	if p.missing != nil {
		return p.missing
	}
	if len(p.shape) > 0 {
		return &httpapi.ItemsInvalid{Problems: p.problems(), Omitted: p.omitted}
	}
	if n := p.need(); n != nil && !who.AllowConnection {
		return n
	}
	if p.stale != nil {
		return p.stale
	}
	if p.taken != nil {
		return p.taken
	}
	if len(p.compile) > 0 {
		return &httpapi.ItemsInvalid{Problems: p.problems(), Omitted: p.omitted}
	}
	return nil
}

// Apply implements httpapi.DefinitionItems: the change is stored as one new set by a one-shot proposal, all or none.
func (s *itemsDesk) Apply(ctx context.Context, in httpapi.ItemsInput, who httpapi.ItemsWho) (httpapi.ItemsApplied, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, unlock, err := s.lockedState()
	if err != nil {
		return httpapi.ItemsApplied{}, err
	}
	defer unlock()
	p, err := s.plan(ctx, st, in, true)
	if err != nil {
		return httpapi.ItemsApplied{}, err
	}
	if err := p.refusal(who); err != nil {
		return httpapi.ItemsApplied{}, err
	}
	res, err := proposeOnce(ctx, st, s.d.clock, oneShot{command: "definition-items apply", origin: definitions.OriginChange, actor: definitions.Actor{ID: who.ID},
		message: in.Message, changes: p.changes, check: setCheck{st: st}})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return httpapi.ItemsApplied{}, err
		}
		return httpapi.ItemsApplied{}, fmt.Errorf("the change was not stored: %w", err)
	}
	if res.changed && s.follow != nil {
		s.follow(ctx)
	}
	return s.applied(ctx, st, p, res)
}

// applied is the answer of a save: the set the head is, and for each item its id and the revision it has now.
func (s *itemsDesk) applied(ctx context.Context, st *modelState, p *itemPlan, res oneShotResult) (httpapi.ItemsApplied, error) {
	out := httpapi.ItemsApplied{Changed: res.changed, SetNo: res.set.No}
	hash, err := effectiveHash(st.std, res.set)
	if err != nil {
		return out, err
	}
	out.SetHash = hash.String()
	now, err := st.svc.SetItems(ctx, res.set.No)
	if err != nil {
		return out, err
	}
	byName := map[string]definitions.ResolvedItem{}
	for _, it := range now {
		byName[it.Kind+"/"+it.Name] = it
	}
	for _, v := range p.verdicts {
		if it, ok := byName[v.Kind+"/"+v.Name]; ok {
			v.ItemID, v.Revision, v.ContentHash = it.ItemID, it.RevNo, it.ContentHash
		}
		if !res.changed {
			v.Status = "unchanged"
		}
		out.Items = append(out.Items, v)
	}
	return out, nil
}

// Preview implements httpapi.DefinitionItems: what the rows of a sample make of one mapping, computed from the definitions (the head
// with the items of the request laid over it) and the rows given. It opens no secret and reaches no source.
func (s *itemsDesk) Preview(ctx context.Context, in httpapi.PreviewInput) (httpapi.PreviewResult, error) {
	st, _, err := s.head(ctx)
	if err != nil {
		return httpapi.PreviewResult{}, err
	}
	p, err := s.plan(ctx, st, httpapi.ItemsInput{Items: in.Items}, false)
	if err != nil {
		return httpapi.PreviewResult{}, err
	}
	if p.missing != nil {
		return httpapi.PreviewResult{}, p.missing
	}
	if len(p.shape) > 0 || len(p.compile) > 0 {
		return httpapi.PreviewResult{}, &httpapi.ItemsInvalid{Problems: p.problems(), Omitted: p.omitted}
	}
	plan, err := choosePlan(p.plans, in.MappingID, in.Samples)
	if err != nil {
		return httpapi.PreviewResult{}, err
	}
	samples := make(map[string][]any, len(in.Samples))
	for id, raws := range in.Samples {
		for _, raw := range raws {
			var v any
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			if err := dec.Decode(&v); err != nil {
				return httpapi.PreviewResult{}, &httpapi.ItemsInvalid{Problems: []httpapi.ItemProblem{{Item: -1, Pointer: "/samples/" + id, Code: "invalid_input.field_format",
					Params: map[string]any{"expected": "JSON records"}, Message: "a record of the sample is no JSON value"}}}
			}
			samples[id] = append(samples[id], v)
		}
	}
	sp, err := ingest.PreviewSamples(plan, samples, in.MaxRows)
	if err != nil {
		code := "invalid_input.field"
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			code = "invalid_input.field_format"
		}
		return httpapi.PreviewResult{}, &httpapi.ItemsInvalid{Problems: []httpapi.ItemProblem{{Item: -1, Pointer: "/samples", Code: code,
			Params: map[string]any{"reason": "sample_refused"}, Message: errText(err)}}}
	}
	return previewResult(plan, sp, in.MaxRows), nil
}

// choosePlan picks the plan of the mapping the preview is of: the one named, or the only one the set has. A mapping that reads the datasets of
// several sources has a plan for each source (REQ-478); the preview is of one of them, the one whose datasets the samples are of.
func choosePlan(plans []*ingest.Plan, mapping string, samples map[string][]json.RawMessage) (*ingest.Plan, error) {
	var found []*ingest.Plan
	for _, pl := range plans {
		if mapping == "" || pl.Mapping.ID == mapping {
			found = append(found, pl)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1 && mapping != "":
		return sampledPlan(found, mapping, samples)
	case len(found) == 0 && mapping != "":
		return nil, &httpapi.ItemsInvalid{Problems: []httpapi.ItemProblem{{Item: -1, Pointer: "/mapping_id", Code: "not_found.resource",
			Params: map[string]any{"resource": "mapping", "id": mapping}, Message: "the set has no mapping of this id that is read with a source"}}}
	default:
		names := make([]string, 0, len(plans))
		for _, pl := range plans {
			names = append(names, pl.Mapping.ID)
		}
		return nil, &httpapi.ItemsInvalid{Problems: []httpapi.ItemProblem{{Item: -1, Pointer: "/mapping_id", Code: "invalid_input.field_required",
			Params: map[string]any{"candidates": names}, Message: "the set has several mappings (" + strings.Join(names, ", ") + "): say which one"}}}
	}
}

// sampledPlan picks, of the plans of a mapping that reads several sources, the one whose source has a dataset the samples are of.
func sampledPlan(found []*ingest.Plan, mapping string, samples map[string][]json.RawMessage) (*ingest.Plan, error) {
	var sampled []*ingest.Plan
	for _, pl := range found {
		if slices.ContainsFunc(pl.Source.Datasets, func(d ingest.Dataset) bool { return len(samples[d.ID]) > 0 }) {
			sampled = append(sampled, pl)
		}
	}
	if len(sampled) == 1 {
		return sampled[0], nil
	}
	return nil, &httpapi.ItemsInvalid{Problems: []httpapi.ItemProblem{{Item: -1, Pointer: "/samples", Code: "invalid_input.field_required",
		Params: map[string]any{"mapping": mapping}, Message: "the mapping " + mapping + " reads the datasets of several sources: give samples of the datasets of one source"}}}
}

func previewResult(plan *ingest.Plan, sp ingest.SamplePreview, maxRows int) httpapi.PreviewResult {
	out := httpapi.PreviewResult{SourceID: plan.Source.ID, MappingID: plan.Mapping.ID, Unchecked: sp.Unchecked, MaxRows: maxRows}
	for _, d := range sp.Datasets {
		pd := httpapi.PreviewDataset{Dataset: d.Dataset, Rows: d.Rows, Records: d.Records, Unreadable: d.Unreadable, Skipped: d.Skipped, Filtered: d.Filtered, DuplicateKeys: d.DuplicateKeys}
		for _, f := range d.Feeds {
			pd.Feeds = append(pd.Feeds, httpapi.PreviewFeed{Feed: f.Feed, ObjectType: f.ObjectType, Keyed: f.Keyed, Distinct: f.Distinct, NoIdentity: f.NoIdentity, Claims: f.Claims})
		}
		out.Datasets = append(out.Datasets, pd)
	}
	for _, l := range sp.Links {
		out.Links = append(out.Links, httpapi.PreviewLink{Link: l.Link, LinkType: l.LinkType, FromEnds: l.FromEnds, ToEnds: l.ToEnds, Matched: l.Matched, OutsideMay: l.OutsideMay, ToDatasetGiven: l.ToDatasetGiven})
	}
	for _, pb := range sp.Problems {
		out.Problems = append(out.Problems, httpapi.PreviewProblem{Dataset: pb.Dataset, Feed: pb.Feed, Kind: pb.Kind, Field: pb.Field, Key: pb.Key, Reason: pb.Reason, Row: pb.Row})
	}
	return out
}
