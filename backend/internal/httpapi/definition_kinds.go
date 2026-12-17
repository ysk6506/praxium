package httpapi

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// The definitions of the kinds that are not a source or a mapping (ADR-0222, REQ-1270 to REQ-1276): objectives, alert rules, edge definitions and the overlays
// of the types. The routes of this file write them the way the saved queries are written: one call checks the document, opens a branch with the change, puts it
// in review and has its risk graded; the answer says whether it was merged. What a document is, which fields it has and what the check says of it belong to the
// kinds (cmd/praxium gives them through DefinitionKinds); the routes carry them.

// ErrDefinitionItemsOff is the answer of a plan of a source or a mapping on a server that does not hold them (it was not started with -source-ingestion).
var ErrDefinitionItemsOff = errors.New("the server does not hold the definitions of the sources")

// DefinitionKindInfo is what the routes know of a kind of definition.
type DefinitionKindInfo struct {
	Name string
	// Prefix is what an item id of the kind begins with ("ob."); empty for a kind whose item id the store makes (a source, a mapping).
	Prefix string
	// Collection is the path of the routes of the kind ("/v1/objectives").
	Collection string
}

// DocProblem is one thing wrong in a document: where (a JSON Pointer into the document), the stable code, the values the sentence is made of and the sentence.
type DocProblem struct {
	Pointer string
	Code    string
	Params  map[string]any
	Message string
}

// DefinitionPlan is what a document of a kind makes of the definition store.
type DefinitionPlan struct {
	// Name is the name of the item the document is for (the id of an objective), as the document or the path says it.
	Name string
	// Problems are what is wrong; with any, nothing else is given.
	Problems []DocProblem
	// Changes are the changes of the items the document makes (one for most kinds; an overlay may make more).
	Changes []definitions.Change
	// Notices are what the document holds that still works and is going away (a deprecated field); they never keep it from being stored.
	Notices []DocProblem
	// Connection says how the change reaches a source (the reasons of ingest.ClassifyChange), empty for a change that does not: the caller needs run_sources too.
	Connection []string
	// Title is the title of the proposal.
	Title string
}

// OverlayPlanItem is one change of a batch of overlays: the target (the id of the type or trait), the document of a put, or a removal.
type OverlayPlanItem struct {
	Target string
	Body   json.RawMessage
	Remove bool
}

// OverlayBatchPlanner is the optional port of DefinitionKinds that plans several overlay changes as one: the new properties of all of them are numbered one after
// the other and the set they make together is checked once, which planning each change alone against the head cannot do. It gives one plan for each item, in the
// order of the items; the problems of the set as a whole are on the first plan.
type OverlayBatchPlanner interface {
	PlanOverlays(ctx context.Context, items []OverlayPlanItem) ([]DefinitionPlan, error)
}

// DefinitionCatalog is one list of what a document may hold (GET /v1/catalog/{catalog_name}).
type DefinitionCatalog struct {
	Name, Description string
	Items             []DefinitionCatalogItem
}

// DefinitionCatalogItem is one value of a catalog.
type DefinitionCatalogItem struct {
	ID, Description string
	AppliesTo       []string
	Fields          []DefinitionCatalogField
	Attributes      map[string]any
}

// DefinitionCatalogField is one field an item of a catalog reads.
type DefinitionCatalogField struct {
	Name     string
	Required bool
}

// DefinitionKinds is what the routes of the definitions that are not sources or mappings need of the kinds.
type DefinitionKinds interface {
	// Kinds are the kinds the routes write.
	Kinds() []DefinitionKindInfo
	// Catalogs are the lists a document chooses its values from.
	Catalogs() []DefinitionCatalog
	// Plan checks a document of a kind and gives the changes it makes. name is the name of the item (from the path) or empty for a new one, whose name is the
	// id of the document; remove plans the removal of the item name, and body is nil. Nothing is kept.
	Plan(ctx context.Context, kind, name string, body json.RawMessage, remove bool) (DefinitionPlan, error)
}
