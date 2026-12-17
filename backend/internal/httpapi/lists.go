package httpapi

import (
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/contract"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
)

var (
	opsEq        = []string{"equals"}
	opsEqIn      = []string{"equals", "in"}
	opsText      = []string{"equals", "prefix"}
	opsNumber    = []string{"equals", "in", "range"}
	typeSortable = []string{"type_no", "name", "layer"}
)

// registryLists holds every list of the model and catalogue routes, built once:
// the registry and the catalogues do not change while the server runs.
type registryLists struct {
	generation  string
	objectTypes *listDef
	linkTypes   *listDef
	actionTypes *listDef
	traits      *listDef
	schemes     *listDef
	valueTypes  *listDef
	layers      *listDef
	roles       *listDef
	meanings    *listDef
	channels    *listDef
	reasonCodes *listDef
	eventCodes  *listDef
	catalogs    *listDef
	// coverage maps a type id to the ids of the types an end naming it covers (itself and its subtypes).
	typeIDs []string
}

func buildRegistryLists(reg *model.Registry) *registryLists {
	l := &registryLists{generation: reg.Hash().String()[:16]}
	for _, t := range reg.ObjectTypes() {
		l.typeIDs = append(l.typeIDs, t.ID.String())
	}
	l.objectTypes = objectTypeList(reg)
	l.linkTypes = linkTypeList(reg, l)
	l.actionTypes = actionTypeList(reg, l)
	l.traits = traitList(reg)
	l.schemes = schemeList(reg)
	l.valueTypes = valueTypeList(reg)
	l.layers = layerList(reg)
	l.roles = roleList()
	l.meanings = meaningList()
	l.channels = channelList()
	l.reasonCodes = reasonCodeList()
	l.eventCodes = eventCodeList()
	l.catalogs = catalogList()
	return l
}

// finish fixes the closed lists of a definition from its rows.
func finish(d *listDef) *listDef {
	if len(d.rows) > 0 {
		for name := range d.rows[0].out {
			d.outFields = append(d.outFields, name)
		}
		sort.Strings(d.outFields)
	}
	return d
}

func objectTypeList(reg *model.Registry) *listDef {
	d := &listDef{
		filters: map[string][]string{
			"layer": opsEqIn, "namespace": opsEqIn, "status": opsEqIn, "tier": opsEqIn, "name": opsText,
			"trait": opsEqIn, "parent": opsEqIn, "subtype_of": opsEq, "type_no": opsNumber,
		},
		sorts: typeSortable, defSort: []string{"type_no"},
	}
	traits := reg.Traits()
	for _, t := range reg.ObjectTypes() {
		var carried []string
		for _, tr := range traits {
			if reg.HasTrait(t.ID, tr.ID) {
				carried = append(carried, tr.ID.String())
			}
		}
		subtypeOf := []string{t.ID.String()}
		for _, a := range reg.Ancestors(t.ID) {
			subtypeOf = append(subtypeOf, a.String())
		}
		d.rows = append(d.rows, row{
			id: t.ID.String(), out: kgread.ObjectTypeSummary(t),
			vals: map[string]any{
				"layer": string(t.Layer), "namespace": string(t.Namespace), "status": string(t.Status),
				"tier": string(t.EffectiveTier()), "name": t.Name, "trait": carried, "parent": t.Parent.String(),
				"subtype_of": subtypeOf, "type_no": t.TypeNo,
			},
		})
	}
	return finish(d)
}

func linkTypeList(reg *model.Registry, l *registryLists) *listDef {
	d := &listDef{
		filters: map[string][]string{
			"meaning": opsEqIn, "namespace": opsEqIn, "status": opsEqIn, "delay_class": opsEqIn, "name": opsText,
			"from_type": opsEq, "to_type": opsEq, "link_type_no": opsNumber,
		},
		sorts: []string{"link_type_no", "name"}, defSort: []string{"link_type_no"},
	}
	for _, lt := range reg.LinkTypes() {
		from, to := map[string]bool{}, map[string]bool{}
		for _, b := range lt.Bindings {
			for _, id := range kgread.Covered(reg, l.typeIDs, b.From) {
				from[id] = true
			}
			for _, id := range kgread.Covered(reg, l.typeIDs, b.To) {
				to[id] = true
			}
		}
		d.rows = append(d.rows, row{
			id: lt.ID.String(), out: kgread.LinkTypeSummary(lt),
			vals: map[string]any{
				"meaning": string(lt.Meaning), "namespace": string(lt.Namespace), "status": string(lt.Status),
				"delay_class": string(lt.EffectiveDelay()), "name": lt.Name, "link_type_no": lt.LinkTypeNo,
				"from_type": sortedKeys(from), "to_type": sortedKeys(to),
			},
		})
	}
	return finish(d)
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func actionTypeList(reg *model.Registry, l *registryLists) *listDef {
	d := &listDef{
		filters: map[string][]string{
			"namespace": opsEqIn, "status": opsEqIn, "disruption": opsEqIn, "name": opsText, "applies_to": opsEq,
		},
		sorts: []string{"name"}, defSort: []string{"name"},
	}
	for _, a := range reg.ActionTypes() {
		cover := map[string]bool{}
		for _, e := range a.AppliesTo {
			for _, id := range kgread.Covered(reg, l.typeIDs, e) {
				cover[id] = true
			}
		}
		d.rows = append(d.rows, row{
			id: a.ID.String(), out: kgread.ActionTypeView(a),
			vals: map[string]any{
				"namespace": string(a.Namespace), "status": string(a.Status), "disruption": string(a.Disruption),
				"name": a.Name, "applies_to": sortedKeys(cover),
			},
		})
	}
	return finish(d)
}

func traitList(reg *model.Registry) *listDef {
	d := &listDef{filters: map[string][]string{"name": opsText}, sorts: []string{"name"}, defSort: []string{"name"}}
	for _, t := range reg.Traits() {
		d.rows = append(d.rows, row{id: t.ID.String(), out: kgread.TraitView(t), vals: map[string]any{"name": t.Name}})
	}
	return finish(d)
}

func schemeList(reg *model.Registry) *listDef {
	d := &listDef{
		filters: map[string][]string{"namespace": opsEqIn, "name": opsText},
		sorts:   []string{"name"}, defSort: []string{"name"},
	}
	for _, s := range reg.IdentifierSchemes() {
		d.rows = append(d.rows, row{
			id: s.ID.String(), out: kgread.SchemeView(s),
			vals: map[string]any{"namespace": string(s.Namespace), "name": s.Name},
		})
	}
	return finish(d)
}

func valueTypeList(reg *model.Registry) *listDef {
	d := &listDef{
		filters: map[string][]string{"base": opsEqIn, "name": opsText, "builtin": opsEq},
		sorts:   []string{"name"},
	}
	for _, v := range reg.ValueTypes() {
		builtin := v.ID == model.BaseValueTypeID(v.Base)
		text := "false"
		if builtin {
			text = "true"
		}
		d.rows = append(d.rows, row{
			id: v.ID.String(),
			out: map[string]any{
				"id": v.ID.String(), "name": v.Name, "base": string(v.Base), "description": v.Description, "builtin": builtin,
			},
			vals: map[string]any{"base": string(v.Base), "name": v.Name, "builtin": text},
		})
	}
	return finish(d)
}

func layerList(reg *model.Registry) *listDef {
	d := &listDef{}
	for _, layer := range model.Layers() {
		d.rows = append(d.rows, row{
			id: string(layer), vals: map[string]any{},
			out: map[string]any{"layer": string(layer), "type_count": len(reg.TypesInLayer(layer))},
		})
	}
	return finish(d)
}

func roleList() *listDef {
	d := &listDef{}
	for _, r := range access.Roles() {
		abilities := []string{}
		for _, a := range access.AbilitiesOf(r) {
			abilities = append(abilities, string(a))
		}
		d.rows = append(d.rows, row{
			id: string(r), vals: map[string]any{},
			out: map[string]any{"role": string(r), "includes_read": r.IncludesRead(), "abilities": abilities},
		})
	}
	return finish(d)
}

func meaningList() *listDef {
	d := &listDef{}
	for _, spec := range model.MeaningSpecs() {
		params := []map[string]any{}
		for _, p := range spec.Params {
			params = append(params, map[string]any{"name": p.Name, "kind": string(p.Kind), "values": kgread.Strs(p.Values)})
		}
		d.rows = append(d.rows, row{
			id: string(spec.Meaning), vals: map[string]any{},
			out: map[string]any{
				"meaning": string(spec.Meaning), "from_channel": kgread.Opt(string(spec.From)), "to_channel": kgread.Opt(string(spec.To)),
				"from_param": kgread.Opt(spec.FromParam), "spreads": spec.Spreads(), "params": kgread.ToAny(params),
			},
		})
	}
	return finish(d)
}

func channelList() *listDef {
	d := &listDef{}
	states := []string{string(model.StateUp), string(model.StateDown), string(model.StateUnknown)}
	for _, ch := range model.Channels() {
		d.rows = append(d.rows, row{
			id: string(ch), vals: map[string]any{}, out: map[string]any{"channel": string(ch), "states": states},
		})
	}
	return finish(d)
}

// errorCodeList is the catalogue of the codes a screen builds its words from: the codes of the problems of the API (kind problem), which have a status, and the
// codes of the checks of a definition (kind definition_check), which come in errors[] of the answers that check one and have none. Each has the keys of its params.
func errorCodeList(dk DefinitionKinds) *listDef {
	d := &listDef{filters: map[string][]string{"group": opsEqIn, "status": opsNumber, "code": {"prefix"}, "kind": opsEqIn}}
	for _, out := range errorCodeEntries(dk) {
		d.rows = append(d.rows, row{id: out["code"].(string), vals: map[string]any{"group": out["group"], "status": out["status"], "code": out["code"], "kind": out["kind"]}, out: out})
	}
	return finish(d)
}

// errorCodeEntries are the entries of the catalogue as an answer shows them: the codes of the problems, then the codes of the checks of sources and mappings and,
// where the server has the kinds of definition, of the other kinds (objectives, alert rules, edge definitions, saved queries, type overlays), by code.
func errorCodeEntries(dk DefinitionKinds) []map[string]any {
	var out []map[string]any
	for _, p := range contract.ProblemCodes() {
		out = append(out, map[string]any{"code": p.Code, "group": p.Group, "status": p.Status, "kind": "problem", "meaning": p.Meaning, "message": p.Message, "fix": p.Fix, "params": p.Params})
	}
	type check struct {
		meaning string
		params  []string
	}
	checks := map[string]check{}
	for _, c := range ingestsvc.DefinitionCheckCodes() {
		checks[c.Code] = check{c.Meaning, c.Params}
	}
	if dk != nil {
		for _, cat := range dk.Catalogs() {
			if cat.Name != definitionErrorCodes {
				continue
			}
			for _, it := range cat.Items {
				params, _ := it.Attributes["params"].([]string)
				checks[it.ID] = check{it.Description, params}
			}
		}
	}
	codes := make([]string, 0, len(checks))
	for code := range checks {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	for _, code := range codes {
		group, _, _ := strings.Cut(code, ".")
		out = append(out, map[string]any{"code": code, "group": group, "status": nil, "kind": "definition_check", "meaning": checks[code].meaning, "params": nonNilStrings(checks[code].params)})
	}
	return out
}

// definitionErrorCodes is the name of the catalog of the codes of the checks of the kinds of definition (GET /v1/catalog/definition-error-codes).
const definitionErrorCodes = "definition-error-codes"

func reasonCodeList() *listDef {
	d := &listDef{}
	for _, r := range contract.ReasonCodes() {
		d.rows = append(d.rows, row{
			id: r.Code, vals: map[string]any{}, out: map[string]any{"code": r.Code, "meaning": r.Meaning},
		})
	}
	return finish(d)
}

// catalogEntries are the catalogues the server serves; the planned ones are in the contract's registry of planned routes.
var catalogEntries = []struct{ name, href, about string }{
	{"link-meanings", "/v1/catalog/link-meanings", "The eleven meanings of a link and how each spreads state."},
	{"channels", "/v1/catalog/channels", "The six channels of state an object has."},
	{"value-types", "/v1/value-types", "The value types a property can have."},
	{"roles", "/v1/roles", "The eight roles and what each may do."},
	{"layers", "/v1/layers", "The layers the object types are grouped in."},
	{"error-codes", "/v1/catalog/error-codes", "The closed catalogue of error codes."},
	{"reason-codes", "/v1/catalog/reason-codes", "The reasons an action in allowed_actions is refused."},
	{"event-codes", "/v1/catalog/event-codes", "The kinds of events of the stream, with what each means, its fields and what to do."},
}

func catalogList() *listDef {
	d := &listDef{}
	for _, e := range catalogEntries {
		d.rows = append(d.rows, row{
			id: e.name, vals: map[string]any{},
			out: map[string]any{"name": e.name, "href": e.href, "description": e.about},
		})
	}
	return finish(d)
}
