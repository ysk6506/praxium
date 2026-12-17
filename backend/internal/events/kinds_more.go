package events

import "slices"

// The kinds of ADR-0224: what a screen needs to keep itself up to date beside the runs and the changes of the KGs. A kind is never renamed or reused. Like
// every kind they carry ids, codes and numbers and nothing a source gave; whom they go to is judged when they are read (handlers_events_more.go).

// The states a proposal is in, as the events tell them (the states of the definitions).
var proposalStates = []string{"draft", "in_review", "approved", "merged", "closed"}

// The states a run is in while it works, as the events of the stages tell them.
var runStages = []string{"receiving", "computing", "awaiting_confirmation", "applying", "volatile", "settling"}

// The values of the fields of the new kinds.
var (
	closeReasons   = []string{"abandoned", "rejected", "superseded"}
	setOrigins     = []string{"change", "import", "bootstrap", "restore"}
	runTriggers    = []string{"manual", "schedule", "push", "refresh", "webhook_signal"}
	sealKinds      = []string{"sync", "merge", "periodic"}
	healthStates   = []string{"healthy", "degraded", "failing", "paused", "unknown", "affected_upstream"}
	progressUnits  = []string{"rows"}
	trialEnds      = []string{"succeeded", "failed", "canceled"}
	defaultKGField = Field{Name: "kg", Type: FieldID, Meaning: "The KG of the run."}
	// kgAliasField is the alias the KG answers to, which the answer gives beside every `kg` (ADR-0253 decision 4); the log keeps the id only and the alias is put in
	// when the event is read.
	kgAliasField = Field{Name: "kg_alias", Type: FieldCode, Optional: true, Meaning: "The alias the KG answers to (main for the production KG); null for a KG that has none."}
)

func runStageFields(extra ...Field) []Field {
	f := []Field{
		{Name: "run_id", Type: FieldID, Meaning: "The id of the run (R-000007), as GET /v1/sync-runs/{run_id} reads it."},
		{Name: "source_id", Type: FieldID, Meaning: "The source the run reads."},
		defaultKGField, kgAliasField,
	}
	return append(f, extra...)
}

var moreKinds = []Kind{
	{Code: KindRunStarted, Group: "sync_run", Severity: "info", Resource: "sync-runs", Ability: "read",
		Meaning: "A run of a source was opened and goes to work. The runs of a stream tell no start (the objects they changed are told as objects_changed).",
		Check:   "Read the run (GET /v1/sync-runs/{run_id}) for its stage and what it was started with.",
		Fields: runStageFields(
			Field{Name: "trigger", Type: FieldEnum, Values: runTriggers, Meaning: "Who started it: a person (manual), a schedule, an envelope pushed (push) or a refresh."})},
	{Code: KindRunStage, Group: "sync_run", Severity: "info", Resource: "sync-runs", Ability: "read",
		Meaning: "A run came to another stage of its work. A run that ends is told by its own kinds (sync_run_succeeded and the others).",
		Check:   "Read the run to see the stage it is in.",
		Fields: runStageFields(
			Field{Name: "from", Type: FieldEnum, Values: runStages, Optional: true, Meaning: "The stage it was in; left out for the first stage a server tells of a run it took over."},
			Field{Name: "to", Type: FieldEnum, Values: runStages, Meaning: "The stage it came to."})},
	{Code: KindRunProgress, Group: "sync_run", Severity: "info", Resource: "sync-runs", Ability: "read",
		Meaning: "How far a run has got: the rows it has received, over the rows its last successful run received when that is known. It is sent at most once in a few seconds for a run, and only to a caller that reads the whole KG, because a number of rows says how big what is hidden is (ADR-0213).",
		Check:   "Draw a bar from done over total; with no total there is no end to show. Read the run for the rest.",
		Fields: runStageFields(
			Field{Name: "stage", Type: FieldEnum, Values: runStages, Meaning: "The stage the number is of (the receiving)."},
			Field{Name: "unit", Type: FieldEnum, Values: progressUnits, Meaning: "What done and total count."},
			Field{Name: "done", Type: FieldInt, Meaning: "How many the run has done so far."},
			Field{Name: "total", Type: FieldInt, Optional: true, Meaning: "How many the last successful run of the source did; left out when there was none. It is a guide: done may pass it."})},
	{Code: KindTrialEnded, Group: "trial_ingest", Severity: "info", Resource: "trial-ingests", Ability: "inspect_sources",
		Meaning: "A trial ingest is over: it read a source with a definition that is not stored and kept nothing in the KG. It is told only to the person who started it.",
		Check:   "Read the trial (GET /v1/trial-ingests/{trial_id}) for what it found.",
		Fields: []Field{
			{Name: "trial_id", Type: FieldID, Meaning: "The id of the trial (T-000003), as GET /v1/trial-ingests/{trial_id} reads it."},
			{Name: "source_id", Type: FieldID, Meaning: "The source the trial read."},
			defaultKGField, kgAliasField,
			{Name: "stage", Type: FieldEnum, Values: trialEnds, Meaning: "How it ended."},
			{Name: "end_code", Type: FieldCode, Optional: true, Meaning: "The code it ended with; left out when it succeeded."},
			{Name: "created_by", Type: FieldID, Meaning: "Who started it; the event goes to that person only."}}},
	{Code: KindVersionSealed, Group: "kg", Severity: "info", Resource: "kgs", Ability: "read",
		Meaning: "A KG sealed a new version. It is sent to a caller that reads the whole KG, as a version describes the KG as a whole (ADR-0217).",
		Check:   "Read the versions of the KG (GET /v1/kgs/{kg}/graph-versions) again.",
		Fields: []Field{
			{Name: "version_id", Type: FieldRef, Meaning: "The id of the version."},
			{Name: "version_no", Type: FieldInt, Meaning: "The number of the version in its KG."},
			{Name: "seal_kind", Type: FieldEnum, Values: sealKinds, Meaning: "Why it was sealed: after a run (sync), after a merge, or on a period."},
			{Name: "generation", Type: FieldInt, Meaning: "The generation of the KG (it goes up at a restore)."},
		}},
	{Code: KindProposalState, Group: "definition", Severity: "info", Resource: "proposals", Ability: "read_definitions",
		Meaning: "A proposal to change the definitions was made, or came to another state: it went to review, it was approved (all the approvals it needs are in), it was merged or it was closed. An approval that does not yet make it approved says so by a higher approvals with the same state.",
		Check:   "Read the proposal (GET /v1/proposals/{proposal_id}) for its blockers and what it changes.",
		Action:  "Review it, approve it or merge it (an approver, an editor); the allowed_actions of the proposal say what the caller may do.",
		Fields: []Field{
			{Name: "proposal_id", Type: FieldID, Meaning: "The proposal."},
			{Name: "branch_id", Type: FieldID, Meaning: "The branch the proposal is of."},
			{Name: "from", Type: FieldEnum, Values: proposalStates, Optional: true, Meaning: "The state it was in; left out when the proposal was just made."},
			{Name: "to", Type: FieldEnum, Values: proposalStates, Meaning: "The state it is in now."},
			{Name: "approvals", Type: FieldInt, Meaning: "How many approvals it has."},
			{Name: "close_reason", Type: FieldEnum, Values: closeReasons, Optional: true, Meaning: "Why it was closed."},
			{Name: "set_no", Type: FieldInt, Optional: true, Meaning: "The number of the set of the definitions a merge made."},
		}},
	{Code: KindDefinitionMerged, Group: "definition", Severity: "info", Resource: "definition-sets", Ability: "read_definitions",
		Meaning: "The set of the definitions changed: a merge, an apply of items, a restore or an import made a new set. Everything that depends on the definitions may read differently now.",
		Check:   "Read the definitions again (GET /v1/definition-items, GET /v1/object-types and the others you show).",
		Fields: []Field{
			{Name: "set_no", Type: FieldInt, Meaning: "The number of the new set."},
			{Name: "origin", Type: FieldEnum, Values: setOrigins, Meaning: "How the set came to be."},
			{Name: "proposal_id", Type: FieldID, Optional: true, Meaning: "The proposal that was merged into it, when there is one."},
		}},
	{Code: KindHealthChanged, Group: "health", Severity: "info", Resource: "kgs", Ability: "read",
		Meaning: "The health of a resource (a source, a dataset, a type, an attribute and the rest) came to another state. It is sent only to a caller that sees the resource (the same judgement as the health routes).",
		Check:   "Read the health of the resource (GET /v1/kgs/{kg}/health/{resource_kind}/{resource_id}) for the causes.",
		Fields: []Field{
			{Name: "resource_kind", Type: FieldCode, Meaning: "The kind of the resource."},
			{Name: "resource_id", Type: FieldRef, Meaning: "The id of the resource."},
			{Name: "from", Type: FieldEnum, Values: healthStates, Optional: true, Meaning: "The state it was in; left out when it was not judged before."},
			{Name: "to", Type: FieldEnum, Values: healthStates, Meaning: "The state it is in now."},
		}},
	{Code: KindMetricsChanged, Group: "health", Severity: "info", Resource: "kgs", Ability: "read",
		Meaning: "Some series of metrics of a KG moved by more than the threshold of the server (-metrics-change-threshold). The server does not push the points: a dashboard reads them again. At most one event in a period for a KG; the series are cut to those the caller sees.",
		Check:   "Read the metrics again (POST /v1/metrics:query), for the series named when the dashboard shows them.",
		Fields: []Field{
			{Name: "series", Type: FieldMetricRefs, Meaning: "The series that moved: the metric and the resource it is about (at most 100)."},
			{Name: "truncated", Type: FieldBool, Meaning: "True when more series moved than the event names."},
		}},
}

var kinds = slices.Concat(coreKinds, moreKinds)
