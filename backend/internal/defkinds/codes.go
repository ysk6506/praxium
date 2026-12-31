package defkinds

import (
	"sort"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/savedquery"
)

// ErrorCode is a code of a problem of a document of a kind, with what it means and the keys of its params (REQ-1272).
type ErrorCode struct {
	Code string
	// Document is the kind of the document the code is of, or source and mapping for the codes both have (both).
	Document string
	Meaning  string
	Params   []string
}

// ErrorCodes are the codes of the problems a check of a document of any kind gives, sorted by code: those of the sources and the mappings, which
// the ingestion keeps, and those of the other kinds, which are kept here.
func ErrorCodes() []ErrorCode {
	var out []ErrorCode
	checks := append(ingest.ErrorCodes(), ingest.SetErrorCodes()...)
	checks = append(append(checks, ingest.AdapterErrorCodes()...), ingest.ScaleErrorCodes()...)
	for _, c := range checks {
		out = append(out, ErrorCode{Code: c.Code, Document: c.Document, Meaning: c.Meaning, Params: c.Params})
	}
	add := func(kind, code, meaning string, params ...string) {
		out = append(out, ErrorCode{Code: code, Document: kind, Meaning: meaning, Params: params})
	}
	body := func(kind, family string) {
		add(kind, family+".body.invalid", "The body is not the document of this kind (it is not a JSON object, or it has text after the value).", "offset")
		add(kind, family+".field.unknown", "The document has a field that is not one of its fields.", "field")
		add(kind, family+".field.type", "A field of the document is of another JSON type than the field takes.", "expected", "got")
	}
	body("objective", "objective")
	add("objective", observe.CodeID, "The id is not a plain name.")
	add("objective", observe.CodeTargetID, "The target names no feed, type or attribute by an id.")
	add("objective", observe.CodeSeverity, "The severity is not one of the list.", "allowed")
	add("objective", observe.CodePeriod, "The period is not a span in the range.", "min", "max")
	add("objective", observe.CodeAllowedMiss, "The share that may miss is not from 0 up to, not including, 1.", "min", "max_exclusive")
	add("objective", observe.CodeKind, "The kind is not one that is judged.", "allowed")
	add("objective", observe.CodeTargetKind, "The kind of the objective cannot be about this kind of target.", "kind", "allowed")
	add("objective", observe.CodeWithin, "A freshness objective needs the age it may reach as a span in the range.", "min", "max")
	add("objective", observe.CodeThresholdOnly, "A freshness objective has within only.")
	add("objective", observe.CodeFillRate, "A fill_rate objective gives min, a share from 0 to 1, and nothing else.", "min", "max")
	add("objective", observe.CodeValidity, "A validity objective gives max, a share from 0 to 1, and nothing else.", "min", "max")
	add("objective", observe.CodeVolume, "A volume objective gives min and max, with min not above max.")
	add("objective", "objective.target.unknown", "No source and mapping of the set makes the feed, the object type or the attribute the objective is about.", "kind", "id")
	add("objective", observe.CodeNameMismatch, "The id of the document is not the name of the item.", "name", "id")
	body("alert_rule", "alert_rule")
	add("alert_rule", alert.CodeID, "The id is not a lowercase name.")
	add("alert_rule", alert.CodeKind, "The kind is not one of the list.", "allowed")
	add("alert_rule", alert.CodeKindUnavailable, "The kind is named in the design and has no detection yet.", "kind")
	add("alert_rule", alert.CodeSeverity, "The severity is not one of the list.", "allowed")
	add("alert_rule", alert.CodeRoute, "The route is not a routing key of the deployment.")
	add("alert_rule", alert.CodeResourceKind, "The resource kind is not one of the list.", "allowed")
	add("alert_rule", alert.CodeResourceID, "The resource id is not an id of a resource, or resource_kind is missing.")
	add("alert_rule", alert.CodeMatchObjective, "An objective is named by a rule of the kind objective_missed only.")
	add("alert_rule", alert.CodeMinState, "min_state belongs to a rule of the kind health_worsened and is degraded or failing.", "allowed")
	add("alert_rule", "alert_rule.match.resource_id.unknown", "No source and mapping of the set makes the resource the rule names.", "kind", "id")
	add("alert_rule", "alert_rule.match.objective.unknown", "The set has no objective of the id the rule names.", "id")
	add("alert_rule", alert.CodeNameMismatch, "The id of the document is not the name of the item.", "name", "id")
	exceptionCodes(add, body)
	body("edge_definition", "edge_definition")
	add("edge_definition", CodeEdgeName, "The id of the document is not the name of the item.", "name", "id")
	add("edge_definition", savedquery.CodeEdgeName, "The id cannot be the name of a view.")
	add("edge_definition", savedquery.CodeEdgeSQL, "The text of the SELECT is refused by the screen of the saved queries.")
	add("edge_definition", savedquery.CodeEdgeShape, "The SELECT does not give src and dst.")
	add("edge_definition", savedquery.CodeEdgeExists, "The view would take the name of a view of the model.")
	body("saved_query", "saved_query")
	add("saved_query", CodeSavedQueryName, "The id of the document is not the name of the item.", "name", "id")
	for _, c := range []struct{ code, meaning string }{
		{savedquery.CodeRequired, "A field that is needed is missing."}, {savedquery.CodeFormat, "A field is not in the form the field takes."},
		{savedquery.CodeValue, "A value is not one the field takes."}, {savedquery.CodeDuplicate, "A name is given twice."},
		{savedquery.CodeParamUndecl, "The text uses a named value that params does not declare."}, {savedquery.CodeParamUnused, "A declared value is not used by the text."},
		{savedquery.CodeParamDefault, "The default of a value is not of its type."}, {savedquery.CodeSQLRefused, "The text of the SELECT is refused."},
		{savedquery.CodeSQLStar, "The SELECT lists its columns with *."}, {savedquery.CodeSQLPrepare, "The database could not prepare the SELECT."},
		{savedquery.CodeLimit, "A limit is over what the executor allows."}, {savedquery.CodeToolName, "Two saved queries make the same name of a tool."},
	} {
		add("saved_query", c.code, c.meaning)
	}
	body("type_overlay", "type_overlay")
	add("type_overlay", "type_overlay.overlay_target", "The target is missing, unknown or not a standard object type or trait.")
	add("type_overlay", "type_overlay.overlay_name", "A property has an id, a name or an alias that breaks the naming rule.")
	add("type_overlay", "type_overlay.overlay_number", "A property has a number outside the range of the organization.")
	add("type_overlay", "type_overlay.overlay_field", "A field or a value is one that organization properties do not take yet.")
	add("type_overlay", "type_overlay.overlay_value_type", "A property has a value type that a flat file cannot give.")
	add("type_overlay", "type_overlay.overlay_limit", "The overlay is over one of the size limits.")
	add("type_overlay", "type_overlay.overlay_duplicate", "A target or a property id is given twice.")
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

// exceptionCodes are the codes of the problems of a document of the exceptions of identity.
func exceptionCodes(add func(kind, code, meaning string, params ...string), body func(kind, family string)) {
	body("identity_exceptions", "identity_exceptions")
	add("identity_exceptions", duplicates.CodeType, "The document does not say the object type its decisions are about.")
	add("identity_exceptions", duplicates.CodeTypeName, "The type of the document is not the name of the item.", "name", "type")
	add("identity_exceptions", duplicates.CodePair, "The pair of a row is not the ids of two different objects, the smaller first.")
	add("identity_exceptions", duplicates.CodeVerdict, "The verdict is not same or different.", "allowed")
	add("identity_exceptions", duplicates.CodeSurvivor, "The survivor is not one of the two objects of a pair decided to be the same.")
	add("identity_exceptions", duplicates.CodeReason, "The reason is missing or too long.", "max")
	add("identity_exceptions", duplicates.CodeEvidenceRef, "The evidence is not the id of a candidate.")
	add("identity_exceptions", duplicates.CodeRowKey, "A key of a row is not of one of its two objects, has no scheme or value, or there are too many.", "max")
	add("identity_exceptions", duplicates.CodeRowRecord, "A representative record of a row is not of one of its two objects, has no feed or hash, or there are too many.", "max")
	add("identity_exceptions", duplicates.CodeAssignment, "A row gives key lines to a side but is not a decision of different, gives too many, names a line that is not a key line reference (kl-...), names one twice, or gives one to an object that is not of the pair.", "max")
	add("identity_exceptions", duplicates.CodeDuplicate, "Two rows decide the same pair.")
	add("identity_exceptions", duplicates.CodeTooMany, "The item holds more rows than an item may.", "max")
	add("identity_exceptions", duplicates.CodeTypeUnknown, "The type is not an object type of the model of the set.", "type")
}
