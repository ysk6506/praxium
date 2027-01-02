package defkinds

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/savedquery"
)

// Kind is a kind of definition item.
type Kind struct {
	// Name is the kind of the item (definitions.Kind...).
	Name        string
	Title       string
	Description string
	// Schema is the component of the contract that holds the document a screen writes; ReadSchema the one the item reads back as (the same unless
	// the store keeps the document in another form than it is written in: an overlay).
	Schema, ReadSchema string
	// Prefix is the prefix of the id of the item ("ob."); empty for a kind whose item id the store makes (a source, a mapping).
	Prefix string
	// Collection is the path of the routes that write an item of the kind (POST, PUT, DELETE and :validate). Every kind has one (ADR-0245).
	Collection string
	// Doc is the Go type the document is read into; the schema is made from it.
	Doc reflect.Type
}

// Kinds are the kinds of definition item in the order the guide names them.
func Kinds() []Kind {
	return []Kind{
		{Name: ingest.ItemKindSource, Title: "Source", Schema: "SourceBody", ReadSchema: "SourceBody", Collection: "/v1/source-definitions", Doc: reflect.TypeOf(ingest.Source{}),
			Description: "A place data comes from: the adapter, how it is reached (with secrets by reference only) and the datasets it gives, each with its columns and natural key."},
		{Name: ingest.ItemKindMapping, Title: "Mapping", Schema: "MappingBody", ReadSchema: "MappingBody", Collection: "/v1/mapping-definitions", Doc: reflect.TypeOf(ingest.Mapping{}),
			Description: "What the datasets of a source make of the KG: the refinements that tidy the rows, the feeds that make objects of them and the link definitions."},
		{Name: model.OverlayKind, Title: "Type overlay", Schema: "TypeOverlayInput", ReadSchema: "TypeOverlayBody", Prefix: "ov.", Collection: "/v1/type-overlays",
			Doc:         reflect.TypeOf(model.OrgModelOverlay{}),
			Description: "The properties an organization adds to one standard object type or trait. It is written as the overlay of the file of organization properties (the ids and numbers are given when it is stored) and read back as it is stored."},
		{Name: definitions.KindSavedQuery, Title: "Saved query", Schema: "SavedQueryRequest", ReadSchema: "SavedQueryRequest", Prefix: definitions.SavedQueryItemPrefix, Collection: "/v1/saved-queries",
			Doc:         reflect.TypeOf(savedquery.Doc{}),
			Description: "One SELECT with named values that a caller runs, over REST and as a tool, in the grade of the caller."},
		{Name: definitions.KindEdgeDefinition, Title: "Edge definition", Schema: "EdgeDefinitionBody", ReadSchema: "EdgeDefinitionBody", Prefix: definitions.EdgeItemPrefix, Collection: "/v1/edge-definitions",
			Doc:         reflect.TypeOf(savedquery.EdgeDoc{}),
			Description: "A SELECT that gives src and dst, which becomes a view of the query schema of every KG, so that the graph functions take its name as an edge."},
		{Name: definitions.KindObjective, Title: "Objective", Schema: "ObjectiveBody", ReadSchema: "ObjectiveBody", Prefix: definitions.ObjectiveItemPrefix, Collection: "/v1/objectives",
			Doc:         reflect.TypeOf(observe.ObjectiveDoc{}),
			Description: "A target a feed, a type or an attribute has to keep (freshness, fill rate, validity or volume), judged each time the health is evaluated."},
		{Name: definitions.KindAlertRule, Title: "Alert rule", Schema: "AlertRuleBody", ReadSchema: "AlertRuleBody", Prefix: definitions.AlertRuleItemPrefix, Collection: "/v1/alert-rules",
			Doc:         reflect.TypeOf(alert.RuleDoc{}),
			Description: "What kind of trouble raises an alert, how severe it is and the routing key of whoever owns it."},
		{Name: definitions.KindIdentityExceptions, Title: "Identity exceptions", Schema: "IdentityExceptionsBody", ReadSchema: "IdentityExceptionsBody", Prefix: definitions.IdentityExceptionsItemPrefix, Collection: "/v1/identity-exceptions",
			Doc:         reflect.TypeOf(duplicates.ExceptionsDoc{}),
			Description: "The decisions of people about pairs of objects of one type: each row says that two objects are one thing (same) or two (different), with the reason. It is written by deciding a duplicate candidate."},
	}
}

// SchemaVersion is the version of the form of the documents the server writes, the same for every kind now (ADR-0245). A document that is stored keeps the
// version it was written in; ReadableVersions are the ones the server reads: the versions of the same major line that it can still interpret.
const SchemaVersion = 1

// ReadableVersions are the versions of the form of a document the server reads (a stored revision of an older one is interpreted, never rewritten).
func ReadableVersions() []int { return []int{SchemaVersion} }

// Deprecated is a field of a document that is going away: it is still taken, and a check says so beside the problems without refusing the document, until a
// new version of the form takes it out (ADR-0245, the rules of the compatibility of a definition body).
type Deprecated struct {
	// Pointer is the place of the field in the document (a JSON Pointer).
	Pointer string
	// Use is what to write instead.
	Use string
}

// deprecatedFields are the fields of each kind that are deprecated. No field is yet: a field is put here before it is taken out of the form.
var deprecatedFields = map[string][]Deprecated{}

// Notices tell what a document holds that still works and is going away: a field marked deprecated that the document has. They are shaped like problems and
// never make a check fail.
func Notices(kind string, body []byte) []Problem {
	var doc any
	if len(deprecatedFields[kind]) == 0 || json.Unmarshal(body, &doc) != nil {
		return nil
	}
	var out []Problem
	for _, d := range deprecatedFields[kind] {
		if has(doc, d.Pointer) {
			out = append(out, Problem{Pointer: d.Pointer, Code: "definition.deprecated_field", Params: map[string]any{"use": d.Use},
				Message: "the field is deprecated and a later version of the form takes it out; use " + d.Use})
		}
	}
	return out
}

// has says whether the JSON value has a value at the pointer.
func has(v any, pointer string) bool {
	for _, part := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		m, ok := v.(map[string]any)
		if !ok {
			return false
		}
		if v, ok = m[part]; !ok {
			return false
		}
	}
	return true
}

// Lookup finds a kind by its name.
func Lookup(name string) (Kind, bool) {
	for _, k := range Kinds() {
		if k.Name == name {
			return k, true
		}
	}
	return Kind{}, false
}

// ByCollection finds the kind a collection path writes.
func ByCollection(path string) (Kind, bool) {
	for _, k := range Kinds() {
		if k.Collection == path {
			return k, true
		}
	}
	return Kind{}, false
}

// ItemID is the id of the item of a document of the kind with this name (id), or "" for a kind whose item id the store makes.
func (k Kind) ItemID(name string) string {
	if k.Prefix == "" {
		return ""
	}
	return k.Prefix + name
}

// Check judges the document of an item of a kind with what needs no database and no other item: the shape, the fields, the values and the rules
// between fields. A kind without such a check (a type overlay, whose check needs the standard model: OverlayProblems) and a kind that is not one
// give false.
func Check(kind string, body []byte) ([]Problem, bool) {
	out, ok := check(kind, body)
	for i := range out {
		if out[i].Params == nil {
			out[i].Params = map[string]any{}
		}
	}
	return out, ok
}

func check(kind string, body []byte) ([]Problem, bool) {
	switch kind {
	case ingest.ItemKindSource:
		_, err := ingest.ParseAdapterSource(bytes.NewReader(body))
		return ingestProblems(err), true
	case ingest.ItemKindMapping:
		_, err := ingest.ParseMapping(bytes.NewReader(body))
		return ingestProblems(err), true
	case definitions.KindObjective:
		_, ps := observe.ParseObjective(body)
		out := make([]Problem, len(ps))
		for i, p := range ps {
			out[i] = Problem{Pointer: p.Pointer, Code: p.Code, Params: p.Params, Message: p.Message}
		}
		return out, true
	case definitions.KindAlertRule:
		_, ps := alert.ParseRule(body)
		out := make([]Problem, len(ps))
		for i, p := range ps {
			out[i] = Problem{Pointer: p.Pointer, Code: p.Code, Params: p.Params, Message: p.Message}
		}
		return out, true
	case definitions.KindIdentityExceptions:
		return exceptionsProblems(body), true
	case definitions.KindEdgeDefinition:
		var doc savedquery.EdgeDoc
		if p := strictDecode("edge_definition", body, &doc); p != nil {
			return []Problem{*p}, true
		}
		return queryProblems(doc.Validate()), true
	case definitions.KindSavedQuery:
		var doc savedquery.Doc
		if p := strictDecode("saved_query", body, &doc); p != nil {
			return []Problem{*p}, true
		}
		_, ps := doc.Normalize().Validate()
		return queryProblems(savedquery.Errors(ps)), true
	}
	return nil, false
}

// CheckItem is Check with the name of the item: the id the document says has to be the name of the item (the id of a saved query, an edge
// definition, an objective or a rule). A document that is not one gets no second problem.
func CheckItem(kind, name string, body []byte) ([]Problem, bool) {
	out, ok := Check(kind, body)
	if !ok || len(out) > 0 {
		return out, ok
	}
	if kind == definitions.KindIdentityExceptions {
		return exceptionsNameProblems(name, body), true
	}
	var head struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &head)
	if head.ID == name {
		return out, true
	}
	code := map[string]string{definitions.KindObjective: observe.CodeNameMismatch, definitions.KindAlertRule: alert.CodeNameMismatch,
		definitions.KindSavedQuery: CodeSavedQueryName, definitions.KindEdgeDefinition: CodeEdgeName}[kind]
	if code == "" {
		return out, true
	}
	return []Problem{{Pointer: "/id", Code: code, Params: map[string]any{"name": name, "id": head.ID},
		Message: fmt.Sprintf("the %s is named %s and its document says %s", strings.ReplaceAll(kind, "_", " "), name, head.ID)}}, true
}

// exceptionsProblems are the problems of a document of the exceptions of identity.
func exceptionsProblems(body []byte) []Problem {
	doc, ps := duplicates.ParseExceptions(body)
	if len(ps) == 0 {
		ps = doc.Contradictions()
	}
	out := make([]Problem, len(ps))
	for i, p := range ps {
		out[i] = Problem{Pointer: p.Pointer, Code: p.Code, Params: p.Params, Message: p.Message}
	}
	return out
}

// exceptionsNameProblems says that the type of the document of the exceptions of identity is the name of its item.
func exceptionsNameProblems(name string, body []byte) []Problem {
	var head struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(body, &head)
	if head.Type == name {
		return nil
	}
	return []Problem{{Pointer: "/type", Code: duplicates.CodeTypeName, Params: map[string]any{"name": name, "type": head.Type},
		Message: fmt.Sprintf("the exceptions are of the type %s and their document says %s", name, head.Type)}}
}

// The codes of the problems that belong to no one document check.
const (
	CodeSavedQueryName = "saved_query.id.name_mismatch"
	CodeEdgeName       = "edge_definition.id.name_mismatch"
)

func queryProblems(ps []savedquery.Problem) []Problem {
	out := make([]Problem, len(ps))
	for i, p := range ps {
		out[i] = Problem{Pointer: p.Pointer, Code: p.Code, Params: map[string]any{}, Message: p.Message}
	}
	return out
}

func decodeProblem(family string, err error) *Problem {
	ptr, reason, params := kernel.DecodeProblem(err)
	code := family + ".body.invalid"
	switch reason {
	case "unknown_field":
		code = family + ".field.unknown"
	case "type":
		code = family + ".field.type"
	}
	return &Problem{Pointer: ptr, Code: code, Params: params, Message: "the body is not the document of this kind: " + err.Error()}
}

// ingestProblems are the problems of a source or a mapping document, each at its pointer in the document.
func ingestProblems(err error) []Problem {
	if err == nil {
		return nil
	}
	de, ok := ingest.DefinitionErrorsOf(err)
	if !ok {
		return []Problem{{Code: "definition.unreadable", Params: map[string]any{}, Message: err.Error()}}
	}
	out := make([]Problem, 0, len(de.List))
	for _, e := range de.List {
		params := map[string]any{}
		for k, v := range e.Params {
			params[k] = v
		}
		out = append(out, Problem{Pointer: e.Pointer, Code: e.Code, Params: params, Message: e.Message})
	}
	return out
}

// OverlayProblems judges the overlay a person writes (the document of the kind type_overlay) against the standard model: the file form is read, the
// ids and numbers a store would give are filled in, and the overlay is checked and composed with the model. A problem of one property is at
// /properties/N.
func OverlayProblems(base model.Definitions, body []byte) []Problem {
	var entry model.OrgModelOverlay
	if p := strictDecode("type_overlay", body, &entry); p != nil {
		return []Problem{*p}
	}
	file, err := json.Marshal(map[string]any{"format": model.OrgModelFormat, "version": model.OrgModelVersion, "overlays": []any{entry}})
	if err != nil {
		return []Problem{{Code: "type_overlay.body.invalid", Params: map[string]any{}, Message: err.Error()}}
	}
	wanted, err := model.ParseOrgModelFile(file, base)
	if err != nil {
		return []Problem{overlayProblem(entry, err)}
	}
	next := 0
	filled := model.FillOverlays(base, nil, wanted, func() int { next++; return model.OrgNumberBase + next - 1 })
	var errs []*kernel.Error
	for _, o := range filled {
		errs = append(errs, model.CheckOverlay(o)...)
	}
	if len(errs) == 0 {
		_, errs = model.ComposeRegistry(base, filled)
	}
	out := make([]Problem, 0, len(errs))
	for _, e := range errs {
		out = append(out, overlayProblem(entry, e))
	}
	return out
}

// overlayProblem puts an error of the overlay at the property its sentence names, or at the document.
func overlayProblem(entry model.OrgModelOverlay, err error) Problem {
	text := plainText(err)
	pointer := ""
	for i, p := range entry.Properties {
		if (p.Name != "" && strings.Contains(text, p.Name)) || (p.ID != "" && strings.Contains(text, p.ID)) {
			pointer = fmt.Sprintf("/properties/%d", i)
			break
		}
	}
	return Problem{Pointer: pointer, Code: "type_overlay." + strings.TrimPrefix(string(kernel.CodeOf(err)), "model_"), Params: map[string]any{}, Message: text}
}

// plainText is the text of an error without its code.
func plainText(err error) string {
	var ke *kernel.Error
	if !errors.As(err, &ke) {
		return err.Error()
	}
	if ke.Cause != nil {
		return ke.Message + ": " + ke.Cause.Error()
	}
	return ke.Message
}
