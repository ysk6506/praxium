package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The plan of a change of the definition items (defitems.go): the items of the request read against the head, what each is, and what is
// wrong in them and in the set they make.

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
	p.explainStale(ctx, byID)
	if len(p.shape) > 0 || p.missing != nil || in.DocumentsOnly {
		return p, nil
	}
	return p, s.compileSet(ctx, p)
}

// explainStale says which fields of the stale item changed since the revision the caller read: the revisions of the item are kept, so the two documents are
// compared. When the service cannot tell, the list stays nil and the answer leaves changed_fields out.
func (p *itemPlan) explainStale(ctx context.Context, byID map[string]definitions.ResolvedItem) {
	if p.stale == nil || p.st == nil {
		return
	}
	if revs, err := p.st.svc.ItemHistory(ctx, p.stale.ItemID); err == nil {
		p.stale.Changed = httpapi.ChangedSince(revs, p.stale.Sent, byID[p.stale.ItemID].RevNo)
	}
}

// resolved is an item of the change set against the head: the id it has there (none for a new one), the item it names there when it
// exists, and its kind and name.
type resolved struct {
	id         string
	have       definitions.ResolvedItem
	exists     bool
	kind, name string
}

// resolveItem finds the item of the request in the head by its id; a new item (no id) has to say its kind and name. A preview names an
// item that exists by its kind and name, as there is no tag to hold it to. It gives false for an id that is of no item.
func (p *itemPlan) resolveItem(i int, in httpapi.ItemInput, byID, byName map[string]definitions.ResolvedItem, withTags bool) (resolved, bool) {
	r := resolved{id: in.ItemID, kind: in.Kind, name: in.Name}
	if (!withTags || in.IfMatch != "") && r.id == "" { // an item that exists may be named by its kind and name; a tag says the caller means to change it
		if other, ok := byName[r.kind+"/"+r.name]; ok {
			r.id = other.ItemID
		}
	}
	if r.id == "" {
		p.checkNewItem(i, r.kind, r.name)
		return r, true
	}
	have, ok := byID[r.id]
	if !ok {
		if p.missing == nil {
			p.missing = &httpapi.ItemsMissing{Item: i, ItemID: r.id}
		}
		return r, false
	}
	p.checkSameItem(i, in, have)
	r.have, r.exists, r.kind, r.name = have, true, have.Kind, have.Name
	return r, true
}

func itemAt(i int, field string) string { return fmt.Sprintf("/items/%d/%s", i, field) }

// checkNewItem says what is wrong in the kind and the name of an item that is not in the head yet.
func (p *itemPlan) checkNewItem(i int, kind, name string) {
	if !isItemKind(kind) {
		p.problem(i, itemAt(i, "kind"), "invalid_input.field_format", "the kind is source or mapping", map[string]any{"expected": "source or mapping"})
	}
	if name == "" {
		p.problem(i, itemAt(i, "name"), "invalid_input.field_required", "a new item needs a name, the id of its document", map[string]any{})
	}
}

// checkSameItem says that the kind and the name of an item that is in the head do not change.
func (p *itemPlan) checkSameItem(i int, in httpapi.ItemInput, have definitions.ResolvedItem) {
	if in.Kind != "" && in.Kind != have.Kind {
		p.problem(i, itemAt(i, "kind"), "invalid_input.field_format", "the kind of an item does not change", map[string]any{"expected": have.Kind})
	}
	if in.Name != "" && in.Name != have.Name {
		p.problem(i, itemAt(i, "name"), "invalid_input.field_format", "the name of an item does not change", map[string]any{"expected": have.Name})
	}
}

// firstUse says whether the item is the first of the change that names its kind and name; a second is a problem.
func (p *itemPlan) firstUse(i int, r resolved, seen map[string]bool) bool {
	key := r.kind + "/" + r.name
	if seen[key] {
		p.problem(i, itemAt(i, "item_id"), "invalid_input.field", "the change names this item twice", map[string]any{"reason": "duplicate_item"})
		return false
	}
	if r.kind != "" && r.name != "" {
		seen[key] = true
	}
	return true
}

// checkTag holds an item that exists to the revision it was read with.
func (p *itemPlan) checkTag(i int, ifMatch string, have definitions.ResolvedItem) {
	if ifMatch == "" {
		p.problem(i, itemAt(i, "if_match"), "invalid_input.field_required", "an item that exists is stored with the tag it was read with", map[string]any{})
	} else if ifMatch != httpapi.ItemETag(have.RevNo) && p.stale == nil {
		p.stale = &httpapi.ItemsStale{Item: i, ItemID: have.ItemID, Current: httpapi.ItemETag(have.RevNo), Sent: ifMatch}
	}
}

// readItem reads one item of the change into the plan.
func (p *itemPlan) readItem(i int, in httpapi.ItemInput, byID, byName map[string]definitions.ResolvedItem, seen map[string]bool, withTags bool) {
	if in.Elsewhere {
		return
	}
	r, ok := p.resolveItem(i, in, byID, byName, withTags)
	if !ok || !p.firstUse(i, r, seen) {
		return
	}
	v := httpapi.ItemVerdict{Item: i, ItemID: r.id, Kind: r.kind, Name: r.name, Status: "new", Change: "mapping"}
	if r.exists {
		v.Status, v.Revision, v.ContentHash = "changed", r.have.RevNo, r.have.ContentHash
		if withTags {
			p.checkTag(i, in.IfMatch, r.have)
		}
	} else if other, taken := byName[r.kind+"/"+r.name]; taken && r.name != "" && p.taken == nil {
		p.taken = &httpapi.ItemsNameTaken{Item: i, Kind: r.kind, Name: r.name, ItemID: other.ItemID}
	}
	p.readWhole(i, in, &v, r)
	p.verdicts = append(p.verdicts, v)
}

// readWhole reads what the item is to become: its removal, or its document.
func (p *itemPlan) readWhole(i int, in httpapi.ItemInput, v *httpapi.ItemVerdict, r resolved) {
	switch {
	case in.Remove:
		p.removeItem(i, v, r)
	case isItemKind(r.kind) && r.name != "":
		if body, ok := p.readDocument(i, r.kind, r.name, in.Body); ok {
			p.keep(v, r, body)
		}
	}
}

// removeItem plans the removal of an item that exists; taking a source out of the definitions is a change of the connection (the source is no
// longer reached), a mapping only a change of the mapping.
func (p *itemPlan) removeItem(i int, v *httpapi.ItemVerdict, r resolved) {
	if !r.exists {
		if p.missing == nil {
			p.missing = &httpapi.ItemsMissing{Item: i, ItemID: r.kind + "/" + r.name}
		}
		return
	}
	v.Status = "removed"
	if r.kind == ingest.ItemKindSource {
		v.Change, v.Reasons = "connection", []string{"removed"}
	}
	p.changes = append(p.changes, definitions.Change{ItemID: r.id, Kind: r.kind, Name: r.name, Remove: true})
}

// keep puts a document that was read well in the verdict of its item and in the changes of the plan.
func (p *itemPlan) keep(v *httpapi.ItemVerdict, r resolved, body json.RawMessage) {
	v.Change, v.Reasons = p.classify(r.kind, r.have, r.exists, body)
	hash, err := definitions.RevisionHash(r.kind, ingest.ItemSchemaVersion, body)
	if err == nil && r.exists && hash == r.have.ContentHash {
		v.Status = "unchanged"
	}
	v.ContentHash = hash
	p.changes = append(p.changes, definitions.Change{ItemID: r.id, Kind: r.kind, Name: r.name, SchemaVersion: ingest.ItemSchemaVersion, Body: body})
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
		p.setProblems(se)
		return nil
	}
	if kernel.CodeOf(err) == kernel.CodeInvalidValue || kernel.CodeOf(err) == kernel.CodeConflict {
		p.compile = append(p.compile, httpapi.ItemProblem{Item: -1, Pointer: "/items", Code: "invalid_input.field", Message: errText(err), Params: map[string]any{"reason": "set_refused"}})
		return nil
	}
	return err
}

// setProblems puts the errors of the check of the set in the plan: at the item of the change they belong to, or at the document.
func (p *itemPlan) setProblems(se *ingest.SetErrors) {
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
}

// emptyState is the state of a folder that holds no definitions yet: the standard model and a store with no head, in memory, so that a
// check of a first change reads what a first save would.
func emptyState(d deps) (*modelState, error) {
	st, err := standardState(d)
	if err != nil {
		return nil, err
	}
	if st.svc, err = definitions.New(definitions.Config{Store: definitions.NewMemoryStore(), Clock: d.clock, IDs: d.ids, Rebase: rebaseKinds}); err != nil {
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
			Params: map[string]any{"item_id": p.stale.ItemID, "current_etag": p.stale.Current}, Message: "the item has a newer revision than the one that was read", Changed: p.stale.Changed})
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
