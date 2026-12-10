package httpapi

import "github.com/ysk6506/praxium/backend/internal/kgread"

// A feature the server does not offer (ADR-0214). Whatever the server was not started for (a flag) or what its store cannot do (memory, file) answers
// one way: 503 server.feature_disabled, with params.feature (which one), params.flag (the start flag that turns it on, when a flag does) and
// params.store (the store it needs, when it needs one). It stays so until an operator starts the server again, so the answer carries no Retry-After and a
// client does not retry it. The same names go to the MCP interface (kgread.FeatureOff).

// feature names a part of the server that a start flag or the store may leave out.
type feature struct{ name, flag, store string }

var (
	featureIngest      = feature{"source_ingestion", "-source-ingestion", "postgres"}
	featureQueries     = feature{"queries", "-queries", "postgres"}
	featureChanges     = feature{"definition_changes", "-store-data-dir", ""}
	featureGraphStores = feature{"graph_stores", "", "postgres"}
	featureAccept      = feature{"definitions_accept", "", "postgres"}
	featureAccess      = feature{"access_management", "-mode production", ""}
	featureEvents      = feature{"events", "-source-ingestion", "postgres"}
	featureGraphQuery  = feature{"graph_query", "", "postgres"}
)

// featureOff answers that the server has not the feature.
func (c *call) featureOff(f feature) { c.failProblem(kgread.FeatureOff(f.name, f.flag, f.store)) }
