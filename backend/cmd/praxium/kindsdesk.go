package main

import (
	"context"
	"encoding/json"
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
}

var _ httpapi.DefinitionKinds = kindsDesk{}

// Kinds implements httpapi.DefinitionKinds.
func (k kindsDesk) Kinds() []httpapi.DefinitionKindInfo {
	var out []httpapi.DefinitionKindInfo
	for _, kind := range defkinds.Kinds() {
		if kind.Prefix == "" || kind.Collection == "" || kind.Name == definitions.KindSavedQuery {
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
	words := strings.ReplaceAll(kind, "_", " ")
	if kind == model.OverlayKind {
		return k.planOverlay(name, body, remove)
	}
	info, ok := defkinds.Lookup(kind)
	if !ok {
		return httpapi.DefinitionPlan{}, nil
	}
	if remove {
		return httpapi.DefinitionPlan{Name: name, Title: "remove the " + words + " " + name,
			Changes: []definitions.Change{{ItemID: info.Prefix + name, Kind: kind, Name: name, Remove: true}}}, nil
	}
	if name == "" { // a new one: its name is the id its document says
		var head struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(body, &head)
		name = head.ID
	} else if filled, changed := withDocumentID(body, name); changed { // the id is the one in the path when the document leaves it out
		body = filled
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
	var wanted []model.Overlay
	title := "remove the overlay of " + target
	var entry model.Overlay
	if remove {
		for _, o := range st.stored {
			if o.Target.ID != target {
				wanted = append(wanted, o)
			}
		}
	} else {
		if ps := defkinds.OverlayProblems(st.base, body); len(ps) > 0 {
			return httpapi.DefinitionPlan{Name: target, Problems: docProblems(ps)}, nil
		}
		var raw any
		_ = json.Unmarshal(body, &raw)
		file, _ := json.Marshal(map[string]any{"format": model.OrgModelFormat, "version": model.OrgModelVersion, "overlays": []any{raw}})
		parsed, err := model.ParseOrgModelFile(file, st.base)
		if err != nil || len(parsed) != 1 {
			return httpapi.DefinitionPlan{}, err
		}
		entry = parsed[0]
		if target != "" && entry.Target.ID != target {
			return httpapi.DefinitionPlan{Name: target, Problems: []httpapi.DocProblem{{Pointer: "/type", Code: "type_overlay.id.name_mismatch",
				Params: map[string]any{"name": target, "id": entry.Target.ID}, Message: "the overlay is of " + target + " and its document is of " + entry.Target.ID}}}, nil
		}
		target = entry.Target.ID
		title = "overlay of " + target
		for _, o := range st.stored {
			if o.Target.ID != target {
				wanted = append(wanted, o)
			}
		}
		wanted = append(wanted, entry)
	}
	p, err := planOverlays(st, wanted)
	if err != nil {
		return httpapi.DefinitionPlan{}, err
	}
	var problems []httpapi.DocProblem
	for _, e := range p.errs {
		problems = append(problems, httpapi.DocProblem{Code: "type_overlay." + strings.TrimPrefix(string(e.Code), "model_"), Params: map[string]any{}, Message: errText(e)})
	}
	for _, c := range p.breaking() {
		problems = append(problems, httpapi.DocProblem{Code: "type_overlay.breaking_change", Message: c.Detail,
			Params: map[string]any{"property": c.Property, "field": c.Field, "target": c.Target}})
	}
	if len(problems) > 0 {
		return httpapi.DefinitionPlan{Name: target, Problems: problems}, nil
	}
	changes, err := overlayChanges(st, p)
	if err != nil {
		return httpapi.DefinitionPlan{}, err
	}
	return httpapi.DefinitionPlan{Name: target, Title: title, Changes: changes}, nil
}

// kindsFor is the kinds of the definitions the server serves: the catalogs and the check of a document need no data folder, the writes do (the routes say so).
func kindsFor(o serveOptions, d wiring) httpapi.DefinitionKinds {
	return kindsDesk{dir: modelFolder(o), d: deps{clock: d.clock, ids: d.ids}}
}
