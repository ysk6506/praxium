package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// itemPlan is what a change is made of once it is read: the items as the store would hold them, what each is, and what is wrong.
type itemPlan struct {
	st    *modelState
	head  definitions.Set
	items []definitions.ResolvedItem // the head's
	// verdicts and changes are for the items of the request in their order; changes only when there is no shape problem.
	verdicts []httpapi.ItemVerdict
	changes  []definitions.Change
	// shape are the problems of the items themselves, before the set is looked at; the typed ones follow, then those of the compile.
	shape   []httpapi.ItemProblem
	missing *httpapi.ItemsMissing
	stale   *httpapi.ItemsStale
	taken   *httpapi.ItemsNameTaken
	compile []httpapi.ItemProblem
	omitted int
	// laid is the set the change makes, and plans what it compiles to.
	laid  []definitions.ResolvedItem
	plans []*ingest.Plan
}

func (p *itemPlan) problem(item int, pointer, code, message string, params map[string]any) {
	p.shape = append(p.shape, httpapi.ItemProblem{Item: item, Pointer: pointer, Code: code, Params: params, Message: message})
}

// need is the first item that changes the connection of a source, or nil.
func (p *itemPlan) need() *httpapi.ItemsNeedConnection {
	for _, v := range p.verdicts {
		if v.Change == "connection" {
			return &httpapi.ItemsNeedConnection{Item: v.Item, Reasons: v.Reasons}
		}
	}
	return nil
}

// plan reads the change against the head: each item (its kind, name, document, revision and class), then the set it makes. withTags
// asks for the revision an existing item was read with (a preview needs none).
func (s *itemsDesk) plan(ctx context.Context, st *modelState, in httpapi.ItemsInput, withTags bool) (*itemPlan, error) {
	p := &itemPlan{st: st}
	if st != nil && st.hasHead {
		p.head = st.head
		var err error
		if p.items, err = st.svc.SetItems(ctx, st.head.No); err != nil {
			return nil, err
		}
	}
	if len(in.Message) > definitions.DefaultMaxMessageLen {
		p.problem(-1, "/message", "invalid_input.field_format", "the message is too long", map[string]any{"max_length": definitions.DefaultMaxMessageLen})
	}
	byID, byName := map[string]definitions.ResolvedItem{}, map[string]definitions.ResolvedItem{}
	for _, it := range p.items {
		if isItemKind(it.Kind) {
			byID[it.ItemID], byName[it.Kind+"/"+it.Name] = it, it
		}
	}
	seen := map[string]bool{}
	for i, item := range in.Items {
		p.readItem(i, item, byID, byName, seen, withTags)
	}
	if len(p.shape) > 0 || p.missing != nil {
		return p, nil
	}
	return p, s.compileSet(ctx, p)
}

// readItem reads one item of the change into the plan.
func (p *itemPlan) readItem(i int, in httpapi.ItemInput, byID, byName map[string]definitions.ResolvedItem, seen map[string]bool, withTags bool) {
	at := func(f string) string { return fmt.Sprintf("/items/%d/%s", i, f) }
	have, exists := definitions.ResolvedItem{}, false
	kind, name := in.Kind, in.Name
	if in.ItemID != "" {
		if have, exists = byID[in.ItemID]; !exists {
			if p.missing == nil {
				p.missing = &httpapi.ItemsMissing{Item: i, ItemID: in.ItemID}
			}
			return
		}
		if kind != "" && kind != have.Kind {
			p.problem(i, at("kind"), "invalid_input.field_format", "the kind of an item does not change", map[string]any{"expected": have.Kind})
		}
		if name != "" && name != have.Name {
			p.problem(i, at("name"), "invalid_input.field_format", "the name of an item does not change", map[string]any{"expected": have.Name})
		}
		kind, name = have.Kind, have.Name
	} else {
		if !isItemKind(kind) {
			p.problem(i, at("kind"), "invalid_input.field_format", "the kind is source or mapping", map[string]any{"expected": "source or mapping"})
		}
		if name == "" {
			p.problem(i, at("name"), "invalid_input.field_required", "a new item needs a name, the id of its document", map[string]any{})
		}
	}
	if key := kind + "/" + name; seen[key] {
		p.problem(i, at("item_id"), "invalid_input.field", "the change names this item twice", map[string]any{"reason": "duplicate_item"})
		return
	} else if kind != "" && name != "" {
		seen[key] = true
	}
	v := httpapi.ItemVerdict{Item: i, ItemID: in.ItemID, Kind: kind, Name: name, Status: "new", Change: "mapping"}
	if exists {
		v.Status, v.Revision, v.ContentHash = "changed", have.RevNo, have.ContentHash
		if withTags && in.IfMatch == "" {
			p.problem(i, at("if_match"), "invalid_input.field_required", "an item that exists is stored with the tag it was read with", map[string]any{})
		} else if withTags && in.IfMatch != httpapi.ItemETag(have.RevNo) && p.stale == nil {
			p.stale = &httpapi.ItemsStale{Item: i, ItemID: have.ItemID, Current: httpapi.ItemETag(have.RevNo)}
		}
	} else if other, taken := byName[kind+"/"+name]; taken && name != "" && p.taken == nil {
		p.taken = &httpapi.ItemsNameTaken{Item: i, Kind: kind, Name: name, ItemID: other.ItemID}
	}
	if !isItemKind(kind) || name == "" {
		p.verdicts = append(p.verdicts, v)
		return
	}
	body, ok := p.readDocument(i, kind, name, in.Body)
	if ok {
		v.Change, v.Reasons = p.classify(kind, have, exists, body)
		hash, err := definitions.RevisionHash(kind, ingest.ItemSchemaVersion, body)
		if err == nil && exists && hash == have.ContentHash {
			v.Status = "unchanged"
		}
		v.ContentHash = hash
		ch := definitions.Change{ItemID: in.ItemID, Kind: kind, Name: name, SchemaVersion: ingest.ItemSchemaVersion, Body: body}
		p.changes = append(p.changes, ch)
	}
	p.verdicts = append(p.verdicts, v)
}

// readDocument checks the document of an item and gives it in the normal form of the store: it is a JSON object that holds no value of
// a secret, that reads as a source or a mapping, and whose id is the name of the item (a mapping without one is given it).
func (p *itemPlan) readDocument(i int, kind, name string, text json.RawMessage) (json.RawMessage, bool) {
	at := fmt.Sprintf("/items/%d/body", i)
	if len(bytes.TrimSpace(text)) == 0 || bytes.Equal(bytes.TrimSpace(text), []byte("null")) {
		p.problem(i, at, "invalid_input.field_required", "an item is stored with its whole document", map[string]any{})
		return nil, false
	}
	if len(text) > definitions.DefaultMaxBodyBytes {
		p.problem(i, at, "invalid_input.body_too_large", "the document is larger than an item of the store may be", map[string]any{"max_bytes": definitions.DefaultMaxBodyBytes})
		return nil, false
	}
	before := len(p.shape)
	p.definitionErrors(i, kind, name, ingest.SecretValues(kind, text))
	if len(p.shape) > before {
		return nil, false
	}
	var parseErr error
	var doc ingest.Source
	var mp ingest.Mapping
	if kind == ingest.ItemKindSource {
		doc, parseErr = ingest.ParseAdapterSource(bytes.NewReader(text))
	} else {
		mp, parseErr = ingest.ParseMapping(bytes.NewReader(text))
		if mp.ID == "" && parseErr == nil {
			text = withID(text, name)
			mp.ID = name
		}
	}
	if parseErr != nil {
		if _, ok := ingest.DefinitionErrorsOf(parseErr); !ok {
			p.problem(i, at, "invalid_input.field_format", errText(parseErr), map[string]any{"expected": "a " + kind + " definition"})
		} else {
			p.definitionErrors(i, kind, name, parseErr)
		}
		return nil, false
	}
	if id := doc.ID + mp.ID; id != name {
		p.problem(i, at+"/id", "invalid_input.field_format", "the id of the document is the name of the item", map[string]any{"expected": name})
		return nil, false
	}
	body, err := definitions.NormalizeBody(text)
	if err != nil {
		p.problem(i, at, "invalid_input.field_format", errText(err), map[string]any{"expected": "a JSON object that the store can hold"})
		return nil, false
	}
	return body, true
}

// definitionErrors puts the errors of a document in the plan, at their place in the body of the request.
func (p *itemPlan) definitionErrors(i int, kind, name string, err error) {
	de, ok := ingest.DefinitionErrorsOf(err)
	if !ok {
		return
	}
	for _, e := range de.List {
		p.problemOf(i, name, fmt.Sprintf("/items/%d/body", i)+e.Pointer, e)
	}
	p.omitted += de.Omitted
}

func (p *itemPlan) problemOf(i int, name, pointer string, e ingest.DefinitionError) {
	params := map[string]any{"name": name}
	for k, v := range e.Params {
		params[k] = v
	}
	p.shape = append(p.shape, httpapi.ItemProblem{Item: i, Document: e.Document, Pointer: pointer, Code: e.Code, Params: params, Message: e.Message})
}

// classify tells what a source changes: the connection or only the mapping (ingest.ClassifyChange). A mapping reaches no source. A
// stored document that cannot be read is no ground to compare with, so what replaces it counts as a new source.
func (p *itemPlan) classify(kind string, have definitions.ResolvedItem, exists bool, body json.RawMessage) (string, []string) {
	if kind != ingest.ItemKindSource {
		return "mapping", nil
	}
	after, err := ingest.ParseAdapterSource(bytes.NewReader(body))
	if err != nil {
		return "connection", []string{"other"}
	}
	var before ingest.Source
	if exists {
		before, _ = ingest.ParseAdapterSource(bytes.NewReader(have.Body))
	}
	ch := ingest.ClassifyChange(before, after)
	return string(ch.Kind), ch.Reasons
}

// compileSet lays the items on the head and compiles every source and mapping of the result together: what is wrong in the items of the
// change is told at their place, and what is wrong in a document that is stored and not in the change (a mapping that reads a column the
// change took out of its source) at the document.
func (s *itemsDesk) compileSet(ctx context.Context, p *itemPlan) error {
	laid, _, err := layOn(p.items, p.changes)
	if err != nil {
		return err
	}
	p.laid = laid
	st := p.st
	if st == nil {
		var serr error
		if st, serr = emptyState(s.d); serr != nil {
			return serr
		}
		p.st = st
	}
	p.plans, err = setCheck{st: st}.compiled(ctx, laid)
	if err == nil {
		return nil
	}
	if se, ok := ingest.SetErrorsOf(err); ok {
		for _, e := range se.List {
			item, pointer := -1, "/definitions/"+e.Document+"/"+e.Name+e.Pointer
			for _, v := range p.verdicts {
				if v.Kind == e.Document && v.Name == e.Name {
					item, pointer = v.Item, fmt.Sprintf("/items/%d/body%s", v.Item, e.Pointer)
				}
			}
			params := map[string]any{"name": e.Name}
			for k, v := range e.Params {
				params[k] = v
			}
			p.compile = append(p.compile, httpapi.ItemProblem{Item: item, Document: e.Document, Pointer: pointer, Code: e.Code, Params: params, Message: e.Message})
		}
		p.omitted += se.Omitted
		return nil
	}
	if kernel.CodeOf(err) == kernel.CodeInvalidValue || kernel.CodeOf(err) == kernel.CodeConflict {
		p.compile = append(p.compile, httpapi.ItemProblem{Item: -1, Pointer: "/items", Code: "invalid_input.field", Message: errText(err), Params: map[string]any{"reason": "set_refused"}})
		return nil
	}
	return err
}

// emptyState is the state of a folder that holds no definitions yet: the standard model and a store with no head, in memory, so that a
// check of a first change reads what a first save would.
func emptyState(d deps) (*modelState, error) {
	st, err := standardState(d)
	if err != nil {
		return nil, err
	}
	if st.svc, err = definitions.New(definitions.Config{Store: definitions.NewMemoryStore(), Clock: d.clock, IDs: d.ids}); err != nil {
		return nil, err
	}
	return st, nil
}

func (p *itemPlan) problems() []httpapi.ItemProblem {
	out := append(append([]httpapi.ItemProblem{}, p.shape...), p.compile...)
	if p.missing != nil {
		out = append(out, httpapi.ItemProblem{Item: p.missing.Item, Pointer: fmt.Sprintf("/items/%d/item_id", p.missing.Item), Code: "not_found.resource",
			Params: map[string]any{"resource": "definition-item", "id": p.missing.ItemID}, Message: "no source or mapping has this id"})
	}
	if p.stale != nil {
		out = append(out, httpapi.ItemProblem{Item: p.stale.Item, Pointer: fmt.Sprintf("/items/%d/if_match", p.stale.Item), Code: "conflict.version_mismatch",
			Params: map[string]any{"item_id": p.stale.ItemID, "current_etag": p.stale.Current}, Message: "the item has a newer revision than the one that was read"})
	}
	if p.taken != nil {
		out = append(out, httpapi.ItemProblem{Item: p.taken.Item, Pointer: fmt.Sprintf("/items/%d/name", p.taken.Item), Code: "conflict.state_not_allowed",
			Params: map[string]any{"reason": "name_taken", "kind": p.taken.Kind, "item_id": p.taken.ItemID}, Message: "an item of this kind has this name"})
	}
	if len(out) > maxItemProblems {
		p.omitted += len(out) - maxItemProblems
		out = out[:maxItemProblems]
	}
	return out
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

// Apply implements httpapi.DefinitionItems: the change is stored as one new set by a one-shot proposal, all or none.
func (s *itemsDesk) Apply(ctx context.Context, in httpapi.ItemsInput, who httpapi.ItemsWho) (httpapi.ItemsApplied, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	disk, err := openDefinitionsDisk(s.dir, false)
	if err != nil {
		return httpapi.ItemsApplied{}, err
	}
	unlock, err := disk.Lock()
	if err != nil {
		if kernel.CodeOf(err) == filejournal.CodeLocked {
			return httpapi.ItemsApplied{}, &httpapi.ItemsBusy{Reason: "the definition store is in use by another praxium command; apply again in a moment"}
		}
		return httpapi.ItemsApplied{}, err
	}
	defer func() { _ = unlock() }()
	st, err := openModelState(s.dir, false, s.d)
	if err != nil {
		return httpapi.ItemsApplied{}, err
	}
	p, err := s.plan(ctx, st, in, true)
	if err != nil {
		return httpapi.ItemsApplied{}, err
	}
	if p.missing != nil {
		return httpapi.ItemsApplied{}, p.missing
	}
	if len(p.shape) > 0 {
		return httpapi.ItemsApplied{}, &httpapi.ItemsInvalid{Problems: p.problems(), Omitted: p.omitted}
	}
	if n := p.need(); n != nil && !who.AllowConnection {
		return httpapi.ItemsApplied{}, n
	}
	if p.stale != nil {
		return httpapi.ItemsApplied{}, p.stale
	}
	if p.taken != nil {
		return httpapi.ItemsApplied{}, p.taken
	}
	if len(p.compile) > 0 {
		return httpapi.ItemsApplied{}, &httpapi.ItemsInvalid{Problems: p.problems(), Omitted: p.omitted}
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
	plan, err := choosePlan(p.plans, in.MappingID)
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

// choosePlan picks the plan of the mapping the preview is of: the one named, or the only one the set has.
func choosePlan(plans []*ingest.Plan, mapping string) (*ingest.Plan, error) {
	var found []*ingest.Plan
	for _, pl := range plans {
		if mapping == "" || pl.Mapping.ID == mapping {
			found = append(found, pl)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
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
