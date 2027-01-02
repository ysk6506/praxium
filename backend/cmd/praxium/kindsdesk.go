package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/defkinds"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// kindsDesk gives the routes of the objectives, the alert rules, the edge definitions and the overlays of the types (httpapi.DefinitionKinds) what a kind is: the
// check of a document, the change it makes to the definitions and the catalogs the documents choose their values from (ADR-0222). The check and the schema are
// defkinds'; an overlay is planned with the state of the definitions of the folder, as `praxium model apply` plans it.
type kindsDesk struct {
	dir string
	d   deps
	// items plans the documents of the sources and the mappings (their check needs the whole of the definitions); nil on a server that does not hold them.
	items httpapi.DefinitionItems
	// dups reads the representative records of the objects a decision is about; nil without PostgreSQL.
	dups *dupDesk
}

var _ httpapi.DefinitionKinds = kindsDesk{}

// Kinds implements httpapi.DefinitionKinds.
func (k kindsDesk) Kinds() []httpapi.DefinitionKindInfo {
	var out []httpapi.DefinitionKindInfo
	for _, kind := range defkinds.Kinds() {
		if kind.Collection == "" || kind.Name == definitions.KindSavedQuery {
			continue
		}
		out = append(out, httpapi.DefinitionKindInfo{Name: kind.Name, Prefix: kind.Prefix, Collection: kind.Collection})
	}
	return out
}

// Catalogs implements httpapi.DefinitionKinds.
func (k kindsDesk) Catalogs() []httpapi.DefinitionCatalog {
	var out []httpapi.DefinitionCatalog
	for _, c := range defkinds.Catalogs() {
		cat := httpapi.DefinitionCatalog{Name: c.Name, Description: c.Description}
		for _, it := range c.Items {
			item := httpapi.DefinitionCatalogItem{ID: it.ID, Description: it.Description, AppliesTo: it.AppliesTo, Attributes: it.Attributes}
			for _, f := range it.Fields {
				item.Fields = append(item.Fields, httpapi.DefinitionCatalogField{Name: f.Name, Required: f.Required})
			}
			cat.Items = append(cat.Items, item)
		}
		out = append(out, cat)
	}
	return out
}

func docProblems(ps []defkinds.Problem) []httpapi.DocProblem {
	out := make([]httpapi.DocProblem, 0, len(ps))
	for _, p := range ps {
		out = append(out, httpapi.DocProblem{Pointer: p.Pointer, Code: p.Code, Params: p.Params, Message: p.Message})
	}
	return out
}

// Plan implements httpapi.DefinitionKinds.
func (k kindsDesk) Plan(ctx context.Context, kind, name string, body json.RawMessage, remove bool) (httpapi.DefinitionPlan, error) {
	plan, err := k.plan(ctx, kind, name, body, remove)
	if err == nil && !remove {
		plan.Notices = docProblems(defkinds.Notices(kind, body))
	}
	return plan, err
}

func (k kindsDesk) plan(ctx context.Context, kind, name string, body json.RawMessage, remove bool) (httpapi.DefinitionPlan, error) {
	words := strings.ReplaceAll(kind, "_", " ")
	if kind == model.OverlayKind {
		return k.planOverlay(name, body, remove)
	}
	if isItemKind(kind) {
		return k.planDocument(ctx, kind, name, body, remove)
	}
	info, ok := defkinds.Lookup(kind)
	if !ok {
		return httpapi.DefinitionPlan{}, nil
	}
	if remove {
		return httpapi.DefinitionPlan{Name: name, Title: "remove the " + words + " " + name,
			Changes: []definitions.Change{{ItemID: info.Prefix + name, Kind: kind, Name: name, Remove: true}}}, nil
	}
	if name == "" { // a new one: its name is the id its document says (the type of the exceptions of identity)
		name = documentName(kind, body)
	} else if kind == definitions.KindIdentityExceptions {
		body = withDocumentType(body, name)
	} else if filled, changed := withDocumentID(body, name); changed { // the id is the one in the path when the document leaves it out
		body = filled
	}
	if kind == definitions.KindIdentityExceptions {
		var err error
		if body, err = k.withRecords(ctx, name, body); err != nil {
			return httpapi.DefinitionPlan{}, err
		}
	}
	if ps, _ := defkinds.CheckItem(kind, name, body); len(ps) > 0 {
		return httpapi.DefinitionPlan{Name: name, Problems: docProblems(ps)}, nil
	}
	norm, err := definitions.NormalizeBody(body)
	if err != nil {
		return httpapi.DefinitionPlan{}, err
	}
	return httpapi.DefinitionPlan{Name: name, Title: words + " " + name,
		Changes: []definitions.Change{{ItemID: info.Prefix + name, Kind: kind, Name: name, SchemaVersion: 1, Body: norm}}}, nil
}

// planDocument plans a source or a mapping: the service of the definition items judges it against the head (the whole set compiled with it, no value of a
// secret) and says how it reaches a source; the caller holds the tag, so the item is named by its kind and name.
func (k kindsDesk) planDocument(ctx context.Context, kind, name string, body json.RawMessage, remove bool) (httpapi.DefinitionPlan, error) {
	if k.items == nil {
		return httpapi.DefinitionPlan{}, httpapi.ErrDefinitionItemsOff
	}
	if name == "" && !remove { // a new one: its name is the id its document says
		var head struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(body, &head)
		name = head.ID
	}
	planned, err := k.items.Plan(ctx, httpapi.ItemsInput{ByName: true, Items: []httpapi.ItemInput{{Kind: kind, Name: name, Body: body, Remove: remove}}}, httpapi.ItemsWho{AllowConnection: true})
	var invalid *httpapi.ItemsInvalid
	if errors.As(err, &invalid) {
		return httpapi.DefinitionPlan{Name: name, Problems: itemProblemsAsDocument(invalid.Problems)}, nil
	}
	if err != nil {
		return httpapi.DefinitionPlan{}, err
	}
	title := kind + " " + name
	if remove {
		title = "remove the " + title
	}
	plan := httpapi.DefinitionPlan{Name: name, Title: title, Changes: planned.Changes}
	for _, v := range planned.Items {
		if v.Change == "connection" {
			plan.Connection = v.Reasons
		}
	}
	return plan, nil
}

// itemProblemsAsDocument are the problems of a change of one item as the problems of its document: the pointer is into the document, not into the items of a
// request.
func itemProblemsAsDocument(ps []httpapi.ItemProblem) []httpapi.DocProblem {
	out := make([]httpapi.DocProblem, 0, len(ps))
	for _, p := range ps {
		pointer := strings.TrimPrefix(p.Pointer, "/items/0/body")
		if strings.HasPrefix(pointer, "/items/0") {
			pointer = strings.TrimPrefix(pointer, "/items/0")
		}
		out = append(out, httpapi.DocProblem{Pointer: pointer, Code: p.Code, Params: p.Params, Message: p.Message})
	}
	return out
}

// withDocumentID puts the id in a document that has none (the one of the path).
func withDocumentID(body json.RawMessage, id string) (json.RawMessage, bool) {
	var doc map[string]json.RawMessage
	if json.Unmarshal(body, &doc) != nil {
		return body, false
	}
	if _, has := doc["id"]; has {
		return body, false
	}
	quoted, _ := json.Marshal(id)
	doc["id"] = quoted
	out, err := json.Marshal(doc)
	if err != nil {
		return body, false
	}
	return out, true
}

// planOverlay plans the overlay of one target: the entry is the way a person writes it (the name of a type or a trait and its properties), the properties
// get the ids and the numbers a store gives, and the change is that of the one item; every other overlay stays as the head holds it.
func (k kindsDesk) planOverlay(target string, body json.RawMessage, remove bool) (httpapi.DefinitionPlan, error) {
	st, err := checkState(k.dir, k.d)
	if err != nil {
		return httpapi.DefinitionPlan{}, err
	}
	wanted, name, problems, err := wantedOverlays(st, target, body, remove)
	if err != nil || len(problems) > 0 {
		return httpapi.DefinitionPlan{Name: name, Problems: problems}, err
	}
	p, err := planOverlays(st, wanted)
	if err != nil {
		return httpapi.DefinitionPlan{}, err
	}
	if problems = planProblems(p); len(problems) > 0 {
		return httpapi.DefinitionPlan{Name: name, Problems: problems}, nil
	}
	changes, err := overlayChanges(st, p)
	if err != nil {
		return httpapi.DefinitionPlan{}, err
	}
	title := "overlay of " + name
	if remove {
		title = "remove the overlay of " + name
	}
	return httpapi.DefinitionPlan{Name: name, Title: title, Changes: changes}, nil
}

// wantedOverlays is the whole of the overlays the caller wants: those of the head, with the one of the target put in place of the stored one (or left out for
// a removal). name is the id of the target; a document that is wrong gives its problems.
func wantedOverlays(st *modelState, target string, body json.RawMessage, remove bool) (wanted []model.Overlay, name string, problems []httpapi.DocProblem, err error) {
	if !remove {
		entry, ps, err := overlayOf(st, target, body)
		if err != nil || len(ps) > 0 {
			return nil, target, ps, err
		}
		target, wanted = entry.Target.ID, []model.Overlay{entry}
	}
	for _, o := range st.stored {
		if o.Target.ID != target {
			wanted = append(wanted, o)
		}
	}
	return wanted, target, nil, nil
}

// overlayOf reads the entry a person wrote into an overlay of the model; target is the one the path names, empty for a new one.
func overlayOf(st *modelState, target string, body json.RawMessage) (model.Overlay, []httpapi.DocProblem, error) {
	if ps := defkinds.OverlayProblems(st.base, body); len(ps) > 0 {
		return model.Overlay{}, docProblems(ps), nil
	}
	var raw any
	_ = json.Unmarshal(body, &raw)
	file, _ := json.Marshal(map[string]any{"format": model.OrgModelFormat, "version": model.OrgModelVersion, "overlays": []any{raw}})
	parsed, err := model.ParseOrgModelFile(file, st.base)
	if err != nil || len(parsed) != 1 {
		return model.Overlay{}, nil, err
	}
	entry := parsed[0]
	if target != "" && entry.Target.ID != target {
		return model.Overlay{}, []httpapi.DocProblem{{Pointer: "/type", Code: "type_overlay.id.name_mismatch", Params: map[string]any{"name": target, "id": entry.Target.ID},
			Message: "the overlay is of " + target + " and its document is of " + entry.Target.ID}}, nil
	}
	return entry, nil, nil
}

// planProblems are the errors of the model a plan found and the breaking changes it makes.
func planProblems(p *modelPlan) []httpapi.DocProblem {
	var out []httpapi.DocProblem
	for _, e := range p.errs {
		out = append(out, httpapi.DocProblem{Code: "type_overlay." + strings.TrimPrefix(string(e.Code), "model_"), Params: map[string]any{}, Message: errText(e)})
	}
	for _, c := range p.breaking() {
		out = append(out, httpapi.DocProblem{Code: "type_overlay.breaking_change", Message: c.Detail, Params: map[string]any{"property": c.Property, "field": c.Field, "target": c.Target}})
	}
	return out
}

// kindsFor is the kinds of the definitions the server serves: the catalogs and the check of a document need no data folder, the writes do (the routes say so).
func kindsFor(o serveOptions, d wiring) kindsDesk {
	return kindsDesk{dir: modelFolder(o), d: d.deps}
}

// documentName is the name a document gives its item: its id, or the type of the exceptions of identity.
func documentName(kind string, body json.RawMessage) string {
	var head struct {
		ID   string `json:"id"`
		Type string `json:"type"`
	}
	_ = json.Unmarshal(body, &head)
	if kind == definitions.KindIdentityExceptions {
		return head.Type
	}
	return head.ID
}

// withDocumentType puts the type of the path in a document of the exceptions of identity that leaves it out.
func withDocumentType(body json.RawMessage, name string) json.RawMessage {
	var doc map[string]json.RawMessage
	if json.Unmarshal(body, &doc) != nil {
		return body
	}
	if _, has := doc["type"]; has {
		return body
	}
	quoted, _ := json.Marshal(name)
	doc["type"] = quoted
	out, err := json.Marshal(doc)
	if err != nil {
		return body
	}
	return out
}
