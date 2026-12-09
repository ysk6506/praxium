package definitions

// The kinds of item that are not read by the ingestion or the model (ADR-0195): the saved query and the edge definition. The unit still
// knows nothing of the body of an item; it only names the two kinds, so that the checks that grade a change and say its scope (core.proposalcheck)
// and the adapters that read the bodies (the saved queries) mean the same word.
const (
	// KindSavedQuery is a saved query: one SELECT with named values (REQ-592).
	KindSavedQuery = "saved_query"
	// KindEdgeDefinition is an edge definition: a SELECT that gives src and dst, which becomes a view of the query schema of every KG (REQ-600).
	KindEdgeDefinition = "edge_definition"
)

// The prefixes of the ID of an item of those kinds: the ID of the item is the prefix and the ID of the query or the edge, so the item of a query
// is the same one whenever it is made (an import twice makes no second item).
const (
	SavedQueryItemPrefix = "sq."
	EdgeItemPrefix       = "ed."
)
