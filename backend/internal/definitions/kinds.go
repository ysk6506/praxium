package definitions

// The kinds of item that are not read by the ingestion or the model (ADR-0195, ADR-0203): the saved query, the edge definition, the objective, the alert rule and the exceptions of identity. The unit still
// knows nothing of the body of an item; it only names the kinds, so that the checks that grade a change and say its scope (core.proposalcheck)
// and the adapters that read the bodies (the saved queries) mean the same word.
const (
	// KindSavedQuery is a saved query: one SELECT with named values (REQ-592).
	KindSavedQuery = "saved_query"
	// KindEdgeDefinition is an edge definition: a SELECT that gives src and dst, which becomes a view of the query schema of every KG (REQ-600).
	KindEdgeDefinition = "edge_definition"
	// KindObjective is an objective: a freshness, a fill rate, a validity or a volume that a feed, a type or an attribute has to keep, judged each time the
	// health is evaluated and recorded as the ratio of the judgements that missed (REQ-182).
	KindObjective = "objective"
	// KindAlertRule is a rule of the alerts: a kind of what goes wrong, how severe it is and the routing key of whoever owns it (REQ-184, REQ-1239). It is
	// judged when an alert is made from a change of the health, and changes nothing in the KG.
	KindAlertRule = "alert_rule"
	// KindIdentityExceptions is the decisions of people about pairs of objects of one type: the item of a type is a list of rows, each the verdict of one pair, same or
	// different (ADR-0242 decision 3). It is merged by row, and it is not in the hash of the sources and mappings (ADR-0235).
	KindIdentityExceptions = "identity_exceptions"
)

// The prefixes of the ID of an item of those kinds: the ID of the item is the prefix and the ID of the query or the edge, so the item of a query
// is the same one whenever it is made (an import twice makes no second item).
const (
	SavedQueryItemPrefix = "sq."
	EdgeItemPrefix       = "ed."
	ObjectiveItemPrefix  = "ob."
	AlertRuleItemPrefix  = "al."
	// IdentityExceptionsItemPrefix is the prefix of an item of the exceptions of identity: ix. and the name of the type.
	IdentityExceptionsItemPrefix = "ix."
)
