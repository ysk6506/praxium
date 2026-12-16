package defkinds

import (
	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

var orgChangeClasses = strs(string(model.ChangeStatic), string(model.ChangeSlow))
var orgStatuses = strs(string(model.StatusActive), string(model.StatusDeprecated), string(model.StatusExperimental))

// modelRules are the rules of the overlay documents: the one a person writes (the file form) and the one the store keeps.
func modelRules() map[string]rule {
	out := map[string]rule{
		"model.orgModelTarget.type":       {Describe: "The id or name of the standard object type the properties are added to; trait is the other way to name a target."},
		"model.orgModelTarget.trait":      {Describe: "The id or name of the standard trait the properties are added to; type is the other way to name a target."},
		"model.orgModelTarget.properties": {Describe: "The properties the organization adds to the target."},
		"model.Overlay.kind":              {Describe: "Always type_overlay.", Enum: strs(model.OverlayKind)},
		"model.Overlay.target":            {Describe: "What the properties are added to."},
		"model.Overlay.properties":        {Describe: "The properties the organization adds, in the order of their ids."},
	}
	out["model.Overlay.schema_version"] = rule{Describe: "The version of the form of the overlay.", Default: model.OverlaySchemaVersion}
	for _, t := range []string{"model.orgModelPropert", "model.Property"} {
		id := "The id of the property, from pr.org. (given when it is stored; send it back to change a property that exists)."
		out[t+".id"] = rule{Describe: id}
		out[t+".attr_no"] = rule{Describe: "The number of the property, from 100000 (given when it is stored)."}
		out[t+".name"] = rule{Describe: "The name of the property: org. and a snake_case name, such as org.management_department."}
		out[t+".aliases"] = rule{Describe: "Other names the property is called by; a renamed property keeps its old name here."}
		out[t+".value_type"] = rule{Describe: "The value type of the property (GET /v1/value-types)."}
		out[t+".unit"] = rule{Describe: "The unit of the value."}
		out[t+".enum_values"] = rule{Describe: "The values the property is limited to, when it is an enum."}
		out[t+".change_class"] = rule{Describe: "How often the value changes: static or slow.", Enum: orgChangeClasses, Default: string(model.ChangeStatic)}
		out[t+".sensitivity"] = rule{Describe: "How sensitive the value is.", Enum: strs("open", "restricted", "confidential"), Default: "open"}
		out[t+".status"] = rule{Describe: "Whether the property is in use; a property that is no longer used is marked deprecated, never deleted.", Enum: orgStatuses, Default: string(model.StatusActive)}
		out[t+".display_names"] = rule{Describe: "The name to show, by language."}
		out[t+".description"] = rule{Describe: "What the property means."}
		out[t+".required"] = rule{Describe: "Whether every object of the target has a value.", Default: false}
		out[t+".scope_key"] = rule{Describe: "Whether the value scopes access.", Default: false}
		out[t+".history_kind"] = rule{Describe: "What a change of the value leaves behind.", Enum: strs("versioned", "volatile")}
		out[t+".fresh_within"] = rule{Describe: "How old the last observation of a value may be before the value is stale: a duration (90m, 36h) or a number of days (7d)."}
		out[t+".superseded_by"] = rule{Describe: "The id of the property that takes the place of this one."}
	}
	return out
}

// observeRules are the rules of the documents of an objective, an alert rule and an edge definition.
func observeRules() map[string]rule {
	return map[string]rule{
		"observe.ObjectiveDoc.id":           {Describe: "The id of the objective, the name of its item: letters, digits and _ . : / # @ + -."},
		"observe.Target.kind":               {Describe: "What the objective is about: a feed, an object type or an attribute.", Enum: strs(observe.ResFeed, observe.ResObjectType, observe.ResAttribute)},
		"observe.Target.id":                 {Describe: "The id of the feed or the object type, or Type.attribute for an attribute."},
		"observe.ObjectiveDoc.target":       {Describe: "What the objective is about; the kind of the objective says which kinds of target it can have (GET /v1/catalog/objective-kinds)."},
		"observe.ObjectiveDoc.kind":         {Describe: "What is judged.", Enum: observe.ObjectiveKinds()},
		"observe.Threshold.within":          {Describe: "freshness: the age the data may reach, as a span from 1m to 366d (90m, 36h, 7d)."},
		"observe.Threshold.min":             {Describe: "fill_rate: the share of objects that have a value, from 0 to 1; volume: the fewest records a run receives."},
		"observe.Threshold.max":             {Describe: "validity: the share of records that may be a problem, from 0 to 1; volume: the most records a run receives."},
		"observe.ObjectiveDoc.threshold":    {Describe: "The number the objective compares; which of its fields are read depends on the kind."},
		"observe.ObjectiveDoc.period":       {Describe: "The period a miss ratio is counted over, a span from 1h to 366d.", Default: "28d"},
		"observe.ObjectiveDoc.allowed_miss": {Describe: "The share of judgements that may miss, from 0 up to, not including, 1.", Default: observe.DefaultAllowedMiss, Min: num(0), Max: num(1)},
		"observe.ObjectiveDoc.severity":     {Describe: "How severe a missed objective is.", Enum: observe.ObjectiveSeverities(), Default: observe.SevWarning},
		"alert.RuleDoc.id":                  {Describe: "The id of the rule, the name of its item: a lowercase name of a letter, then letters, digits, _ and -, up to 64 characters."},
		"alert.RuleDoc.kind":                {Describe: "What kind of trouble raises an alert.", Enum: alert.AvailableKinds()},
		"alert.RuleDoc.severity":            {Describe: "How severe the alert is.", Enum: alert.Severities(), Default: alert.SevWarning},
		"alert.Match.resource_id":           {Describe: "The id of the resource that is the root cause; it goes with resource_kind."},
		"alert.RuleDoc.match":               {Describe: "Narrows the rule to some root causes; a rule that names more of the root cause is chosen first."},
		"alert.RuleDoc.route":               {Default: alert.DefaultRoute},
		"alert.Match.resource_kind":         {Enum: alert.ResourceKinds()},
		"alert.RuleDoc.min_state":           {Enum: alert.MinStates(), Default: observe.Degraded},
		"alert.RuleDoc.enabled":             {Default: true},
		"savedquery.EdgeDoc.id":             {Describe: "The id of the edge definition, the name of its item; it makes the name of the view."},
		"savedquery.EdgeDoc.title":          {Describe: "A short title to show."},
		"savedquery.EdgeDoc.description":    {Describe: "What an edge of the definition means."},
		"savedquery.EdgeDoc.sql":            {Describe: "A SELECT that gives src and dst, the ids of the two ends of an edge."},
	}
}

// duplicateRules are the rules of the document of the exceptions of identity.
func duplicateRules() map[string]rule {
	return map[string]rule{
		"duplicates.ExceptionRow.verdict": {Enum: strs(duplicates.VerdictSame, duplicates.VerdictDifferent)},
		"duplicates.ExceptionRow.pair":    {Describe: "The ids of the two objects, the smaller first; the pair is the key of the row."},
	}
}
