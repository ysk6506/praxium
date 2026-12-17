package events

import (
	"regexp"
	"slices"
	"sort"
)

// FieldType is what a field of an event may hold. A type is a closed form, so that no value of a source and no free text can go out in
// an event (REQ-535): numbers, a value out of a list the kind names, and names that are ids or codes of the product in their form.
type FieldType string

// The types of a field.
const (
	// FieldInt is a whole number of 0 or more.
	FieldInt FieldType = "integer"
	// FieldID is an id a person or the product gave: letters, digits and . _ : - up to 128 characters.
	FieldID FieldType = "id"
	// FieldCode is a code of a closed catalogue: lowercase letters, digits and . _ up to 64 characters, starting with a letter.
	FieldCode FieldType = "code"
	// FieldEnum is one of the values the field lists.
	FieldEnum FieldType = "enum"
	// FieldRef is the id of a resource of the definitions (a source, a dataset, a feed, a type, an attribute): the letters, digits and . _ : / # @ + - of the
	// ids the definitions give, up to 200 characters.
	FieldRef FieldType = "ref"
	// FieldCounts is the list of Count (the rows of a change by type), which a reader may only see the types it may read of.
	FieldCounts FieldType = "counts"
	// FieldTypeName is the name of a type of the model.
	FieldTypeName FieldType = "type_name"
	// FieldIDs is a list of ids as FieldID gives them, at most MaxObjectIDs of them.
	FieldIDs FieldType = "ids"
	// FieldBool is true or false.
	FieldBool FieldType = "boolean"
	// FieldMetricRefs is the list of MetricRef (the series of metrics that moved a lot), which a reader may only see the resources of that it sees.
	FieldMetricRefs FieldType = "metric_refs"
)

// MaxObjectIDs is how many object ids one event of a change of objects carries: a change of more objects is told as several events or, past the
// limit the sender of the events keeps, as one that says truncated and leaves the reader to read again (ADR-0227).
const MaxObjectIDs = 200

// MaxMetricRefs is how many series one event of metrics that changed names: more are told as truncated, and the reader reads the metrics again.
const MaxMetricRefs = 100

// The values of the field change of the event of the objects that changed.
const (
	ChangeVolatile  = "volatile"
	ChangeVersioned = "versioned"
)

// Field is one field of the data of a kind of event.
type Field struct {
	Name     string
	Type     FieldType
	Values   []string
	Optional bool
	Meaning  string
}

// Count is how many rows of a type a change has: the kind of the row (object or link), the type by its name in the model, what happened to
// it (added, changed or retired) and how many.
type Count struct {
	Kind   string `json:"kind"`
	Type   string `json:"type"`
	Change string `json:"change"`
	Rows   int    `json:"rows"`
}

// MetricRef is one series of a metric that moved a lot: the metric by its name in the catalog, and the resource it is about by its kind and id.
type MetricRef struct {
	Metric       string `json:"metric"`
	ResourceKind string `json:"resource_kind"`
	ResourceID   string `json:"resource_id"`
}

func (m MetricRef) valid() bool {
	return codeForm.MatchString(m.Metric) && codeForm.MatchString(m.ResourceKind) && refForm.MatchString(m.ResourceID)
}

// Kind is one kind of event: what it tells, how serious it is, what to look at, what an operator may do, the resource it points at, the
// ability a reader needs for that resource and the fields it may carry. The list of kinds is the contract's list of the codes of events
// (REQ-203, GET /v1/catalog/event-codes).
type Kind struct {
	Code     string
	Group    string
	Meaning  string
	Severity string
	Check    string
	Action   string
	// Resource is the type of the resource the event points at, named as the REST path names it ("sync-runs", "kgs").
	Resource string
	// Ability is the ability a reader needs to read that resource (the name in the role table of access).
	Ability string
	Fields  []Field
}

// The kinds the server makes now. A kind is never renamed or reused.
const (
	KindRunAwaiting  = "sync_run_awaiting_confirmation"
	KindRunSucceeded = "sync_run_succeeded"
	KindRunFailed    = "sync_run_failed"
	KindRunCanceled  = "sync_run_canceled"
	KindKGChanged    = "kg_changed"
	// KindObjectsChanged names the objects of a type that a run or a stream changed (ADR-0227). It carries ids and no value: a reader that may read an
	// object reads it again, and the ids it may not read are not in the event.
	KindObjectsChanged = "objects_changed"
	// The kinds of the runs that tell more than how a run ended (ADR-0224): that it started, which stage it came to, and how far its receiving is.
	KindRunStarted  = "sync_run_started"
	KindRunStage    = "sync_run_stage_changed"
	KindRunProgress = "sync_run_progress"
	// KindTrialEnded is told when a trial ingest is over (ADR-0245): it is told to the person who started it only.
	KindTrialEnded = "trial_ingest_ended"
	// KindVersionSealed is told when a KG seals a version (ADR-0224).
	KindVersionSealed = "kg_version_sealed"
	// The kinds of the definitions (ADR-0224): a proposal came to a state, and the set of the definitions changed.
	KindProposalState    = "proposal_state_changed"
	KindDefinitionMerged = "definition_merged"
	// KindHealthChanged is told when the health of a resource comes to another state (ADR-0224), as the alerts read it.
	KindHealthChanged = "health_changed"
	// KindMetricsChanged tells a reader of the metrics to read them again: some series moved by more than the threshold of the server (ADR-0224).
	KindMetricsChanged = "metrics_changed"
	// The kinds of the alerts (ADR-0216): an issue is opened when a root cause turns bad, resolved when it is not bad any more, and recurred when it turns bad
	// again after it was resolved (the same issue_id with the recurrence number one higher).
	KindIssueOpened   = "issue_opened"
	KindIssueRecurred = "issue_recurred"
	KindIssueResolved = "issue_resolved"
)

// The values of the fields severity and delivery of the events of the alerts.
var (
	issueSeverities = []string{"info", "warning", "critical"}
	issueDeliveries = []string{"webhook", "silenced", "none"}
)

// issueFields are the fields of the three events of an alert. The root cause is named by its kind and id and nothing of what is wrong with it
// beyond the rule that matched; the reader reads the alert by its issue_id (and sees what its grants cover).
func issueFields() []Field {
	return []Field{
		{Name: "issue_id", Type: FieldID, Meaning: "The issue: the same for the same root cause, whenever it comes back."},
		{Name: "recurrence", Type: FieldInt, Meaning: "The number of the time the issue came up: 1 the first time, one more each time it comes back after it was resolved. An alert is named by the pair of issue_id and recurrence."},
		{Name: "kg", Type: FieldID, Meaning: "The KG the root cause is in."},
		kgAliasField,
		{Name: "severity", Type: FieldEnum, Values: issueSeverities, Meaning: "The severity of the rule that matched."},
		{Name: "rule_id", Type: FieldID, Meaning: "The rule that matched."},
		{Name: "route", Type: FieldID, Meaning: "The routing key of the owner the rule names."},
		{Name: "root_kind", Type: FieldCode, Meaning: "The kind of the resource that is the root cause."},
		{Name: "root_id", Type: FieldRef, Optional: true, Meaning: "The id of the resource that is the root cause; left out when it cannot be written in an event (GET /v1/alerts tells it)."},
		{Name: "delivery", Type: FieldEnum, Values: issueDeliveries, Meaning: "webhook: it is sent to the route; silenced: a silence holds it back; none: no webhook is set for the route."},
	}
}

// The values of the field state of the events of a run.
const (
	StateAwaiting  = "awaiting_confirmation"
	StateSucceeded = "succeeded"
	StateFailed    = "failed"
	StateCanceled  = "canceled"
)

var runFields = func(state string, extra ...Field) []Field {
	f := []Field{
		{Name: "run_id", Type: FieldID, Meaning: "The id of the run (R-000007), as GET /v1/sync-runs/{run_id} reads it."},
		{Name: "source_id", Type: FieldID, Meaning: "The source the run reads."},
		{Name: "state", Type: FieldEnum, Values: []string{state}, Meaning: "The state the run came to."},
	}
	return append(f, extra...)
}

var coreKinds = []Kind{
	{Code: KindRunAwaiting, Group: "sync_run", Severity: "info", Resource: "sync-runs", Ability: "read",
		Meaning: "A run of a source waits for a person to confirm what its safeguards held.",
		Check:   "Read the run: its guard says what stopped it.", Action: "Confirm the run or cancel it (an operator).",
		Fields: runFields(StateAwaiting, Field{Name: "kg", Type: FieldID, Meaning: "The KG of the run."}, kgAliasField)},
	{Code: KindRunSucceeded, Group: "sync_run", Severity: "info", Resource: "sync-runs", Ability: "read",
		Meaning: "A run of a source ended and its changes are in the KG.",
		Check:   "Read the run for its report.", Fields: runFields(StateSucceeded, Field{Name: "kg", Type: FieldID, Meaning: "The KG of the run."}, kgAliasField)},
	{Code: KindRunFailed, Group: "sync_run", Severity: "error", Resource: "sync-runs", Ability: "read",
		Meaning: "A run of a source ended as failed.",
		Check:   "Read the run: its end says the class (config, transient, product) and the code.", Action: "Mend the setting and start the run again, or wait and start it again (an operator).",
		Fields: runFields(StateFailed, Field{Name: "kg", Type: FieldID, Meaning: "The KG of the run."}, kgAliasField,
			Field{Name: "end_class", Type: FieldEnum, Values: []string{"config", "transient", "product"}, Optional: true, Meaning: "Why the run failed, in three classes."},
			Field{Name: "end_code", Type: FieldCode, Optional: true, Meaning: "The code the run ended with."})},
	{Code: KindRunCanceled, Group: "sync_run", Severity: "warning", Resource: "sync-runs", Ability: "read",
		Meaning: "A run of a source was canceled by a person or stopped by its safeguards.",
		Check:   "Read the run: its end code says who or what stopped it.", Action: "Start the run again after the cause is dealt with (an operator).",
		Fields: runFields(StateCanceled, Field{Name: "kg", Type: FieldID, Meaning: "The KG of the run."}, kgAliasField,
			Field{Name: "end_code", Type: FieldCode, Optional: true, Meaning: "The code the run ended with."})},
	{Code: KindIssueOpened, Group: "alert", Severity: "warning", Resource: "alerts", Ability: "read",
		Meaning: "A root cause turned bad and an issue was opened for it. Everything that depends on it is part of the same issue.",
		Check:   "Read the alert (GET /v1/alerts/{issue_id}): it names the root cause, the check, and what is affected.", Action: "Acknowledge the alert or silence it for a time (an operator).",
		Fields: issueFields()},
	{Code: KindIssueRecurred, Group: "alert", Severity: "warning", Resource: "alerts", Ability: "read",
		Meaning: "A root cause that was resolved turned bad again. It is the same issue with the next recurrence number.",
		Check:   "Read the alert: its occurrences say when each recurrence began and ended.", Action: "Acknowledge the alert or silence it for a time (an operator).",
		Fields: issueFields()},
	{Code: KindIssueResolved, Group: "alert", Severity: "info", Resource: "alerts", Ability: "read",
		Meaning: "A root cause is not bad any more, and the issue is resolved.",
		Check:   "Read the alert for how long it lasted.", Fields: issueFields()},
	{Code: KindKGChanged, Group: "kg", Severity: "info", Resource: "kgs", Ability: "read",
		Meaning: "The change of a KG moved: a run applied rows to it or wrote volatile values.",
		Check:   "Read what you follow in the KG again; the event carries no value.",
		Fields: []Field{
			{Name: "generation", Type: FieldInt, Meaning: "The generation of the KG (it goes up at a restore)."},
			{Name: "from_seq", Type: FieldInt, Optional: true, Meaning: "The change number the apply began after."},
			{Name: "to_seq", Type: FieldInt, Optional: true, Meaning: "The change number the apply ended at."},
			{Name: "run_id", Type: FieldID, Optional: true, Meaning: "The id of the run that changed the KG; a chunk of an open run of a stream names none."},
			{Name: "volatile_written", Type: FieldInt, Optional: true, Meaning: "How many volatile values the run wrote; they take no change number."},
			{Name: "counts", Type: FieldCounts, Optional: true, Meaning: "The rows of the change by kind, type and change, without the types the reader may not read."},
		}},
	{Code: KindObjectsChanged, Group: "kg", Severity: "info", Resource: "kgs", Ability: "read",
		Meaning: "Objects of a type were changed by a run or by the events of a stream: their ids, and whether their volatile values or their versioned values changed.",
		Check:   "Read the objects again by their ids; the event carries no value. When truncated is true there are more changed objects than the ids it lists: read the type again.",
		Fields: []Field{
			{Name: "type", Type: FieldTypeName, Meaning: "The type the objects are of."},
			{Name: "change", Type: FieldEnum, Values: []string{ChangeVolatile, ChangeVersioned}, Meaning: "volatile: only values that have no history changed; versioned: a value that has history changed or the objects were added."},
			{Name: "object_ids", Type: FieldIDs, Meaning: "The ids of the changed objects of the type that the reader may read, at most 200."},
			{Name: "truncated", Type: FieldBool, Meaning: "True when more objects of the type changed than the ids tell."},
			{Name: "run_id", Type: FieldID, Optional: true, Meaning: "The id of the run that changed them."},
			{Name: "generation", Type: FieldInt, Meaning: "The generation of the KG (it goes up at a restore)."},
		}},
}

// Kinds lists the kinds of events, sorted by code.
func Kinds() []Kind {
	out := make([]Kind, len(kinds))
	copy(out, kinds)
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

// KindOf finds a kind by its code.
func KindOf(code string) (Kind, bool) {
	for _, k := range kinds {
		if k.Code == code {
			return k, true
		}
	}
	return Kind{}, false
}

var (
	idForm   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
	codeForm = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,63}$`)
	// refForm is the id of a resource of the definitions.
	refForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/#@+-]{0,199}$`)
	// typeForm is the name of a type of the model, or #n for a number the model does not have.
	typeForm = regexp.MustCompile(`^[A-Za-z0-9#][A-Za-z0-9_.:#-]{0,127}$`)
)

// forms are the fields whose value is a string of one form.
var forms = map[FieldType]*regexp.Regexp{FieldID: idForm, FieldCode: codeForm, FieldRef: refForm, FieldTypeName: typeForm}

// Valid says whether a value fits the type of a field.
func (f Field) Valid(v any) bool {
	if form, ok := forms[f.Type]; ok {
		s, ok := v.(string)
		return ok && form.MatchString(s)
	}
	switch f.Type {
	case FieldInt:
		return validInt(v)
	case FieldEnum:
		s, ok := v.(string)
		return ok && slices.Contains(f.Values, s)
	case FieldCounts, FieldIDs, FieldMetricRefs:
		return validList(f.Type, v)
	case FieldBool:
		_, ok := v.(bool)
		return ok
	}
	return false
}

// validList says whether a value is a list that fits the type of a field: counts, ids of objects or series of the metrics.
func validList(t FieldType, v any) bool {
	switch t {
	case FieldCounts:
		cs, ok := v.([]Count)
		return ok && slices.IndexFunc(cs, func(c Count) bool { return !c.valid() }) < 0
	case FieldIDs:
		ids, ok := v.([]string)
		return ok && len(ids) <= MaxObjectIDs && slices.IndexFunc(ids, func(s string) bool { return !idForm.MatchString(s) }) < 0
	case FieldMetricRefs:
		refs, ok := v.([]MetricRef)
		return ok && len(refs) <= MaxMetricRefs && slices.IndexFunc(refs, func(m MetricRef) bool { return !m.valid() }) < 0
	}
	return false
}

func validInt(v any) bool {
	switch n := v.(type) {
	case int:
		return n >= 0
	case int64:
		return n >= 0
	}
	return false
}

// valid says whether a count is of a kind, a type and a change the lists know.
func (c Count) valid() bool {
	return c.Rows >= 0 && typeForm.MatchString(c.Type) && slices.Contains([]string{"object", "link"}, c.Kind) &&
		slices.Contains([]string{"added", "changed", "retired"}, c.Change)
}

// ValidCode says whether a text is a code a field of the type code may hold, so that a caller can leave out a code that is not one.
func ValidCode(s string) bool { return codeForm.MatchString(s) }

// ValidRef says whether a text is an id of a resource a field of the type ref may hold.
func ValidRef(s string) bool { return refForm.MatchString(s) }
