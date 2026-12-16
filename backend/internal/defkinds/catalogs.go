package defkinds

import (
	"slices"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// CatalogField is one field of an item of a catalog.
type CatalogField struct {
	Name     string
	Required bool
}

// CatalogItem is one value of a catalog: the text a document holds, what it means, where it can be used and the fields it reads.
type CatalogItem struct {
	ID          string
	Description string
	AppliesTo   []string
	Fields      []CatalogField
	// Attributes are what only this catalog has (the schema of a kind, whether a rule kind detects yet).
	Attributes map[string]any
}

// Catalog is one list of what a document may hold, made from the lists the checks use (REQ-1271), so a screen offers what the server takes.
type Catalog struct {
	Name        string
	Description string
	Items       []CatalogItem
}

func fromIngest(es []ingest.CatalogEntry) []CatalogItem {
	out := make([]CatalogItem, 0, len(es))
	for _, e := range es {
		it := CatalogItem{ID: e.ID, Description: e.Description, AppliesTo: slices.Clone(e.AppliesTo)}
		for _, f := range e.Fields {
			it.Fields = append(it.Fields, CatalogField{Name: f.Name, Required: f.Required})
		}
		out = append(out, it)
	}
	return out
}

func plain(ids []string, about map[string]string) []CatalogItem {
	out := make([]CatalogItem, 0, len(ids))
	for _, id := range ids {
		out = append(out, CatalogItem{ID: id, Description: about[id]})
	}
	return out
}

// Catalogs are the catalogs of the definitions in the order the index lists them. Each is built from the code of the checks, so the lists cannot
// differ from what a check takes (the tests compare them).
func Catalogs() []Catalog {
	kinds := make([]CatalogItem, 0, len(Kinds()))
	for _, k := range Kinds() {
		a := map[string]any{"title": k.Title, "schema": k.Schema, "read_schema": k.ReadSchema, "item_id_prefix": k.Prefix, "collection": k.Collection, "schema_version": SchemaVersion, "readable_versions": ReadableVersions()}
		kinds = append(kinds, CatalogItem{ID: k.Name, Description: k.Description, Attributes: a})
	}
	var codes []CatalogItem
	for _, c := range ErrorCodes() {
		codes = append(codes, CatalogItem{ID: c.Code, Description: c.Meaning, AppliesTo: []string{c.Document},
			Attributes: map[string]any{"params": append([]string{}, c.Params...)}})
	}
	var objKinds []CatalogItem
	for _, k := range observe.ObjectiveKinds() {
		objKinds = append(objKinds, CatalogItem{ID: k, AppliesTo: observe.ObjectiveTargetKinds(k)})
	}
	var ruleKinds []CatalogItem
	for _, k := range alert.Kinds() {
		ruleKinds = append(ruleKinds, CatalogItem{ID: k, Attributes: map[string]any{"available": slices.Contains(alert.AvailableKinds(), k)}})
	}
	sev := plain(alert.Severities(), nil)
	cs := []Catalog{
		{"definition-kinds", "The kinds of definition: the schema a screen builds the form from, the prefix of the item id and the routes that write one.", kinds},
		{"refinement-ops", "The operations of a refinement step, with the fields each reads (applies_to lists the ones it derives).", fromIngest(ingest.OpCatalog())},
		{"parsers", "The parsers of a received file, with the adapters each belongs to.", fromIngest(ingest.ParserCatalog())},
		{"receive-modes", "How a run reads a dataset.", fromIngest(ingest.ReceiveModeCatalog())},
		{"deletion-rules", "What a run does with a record that is gone from the source.", fromIngest(ingest.DeletionRuleCatalog())},
		{"pure-functions", "The functions a mapping may call.", fromIngest(ingest.PureFunctionCatalog())},
		{"cast-types", "The types a column can be cast to.", fromIngest(ingest.CastTypeCatalog())},
		{"auth-kinds", "How a request to a source proves who it is.", fromIngest(ingest.AuthKindCatalog())},
		{"pagination-kinds", "How a source is read in pages.", fromIngest(ingest.PaginationKindCatalog())},
		{"sensitivity-levels", "How sensitive the data of a source is.", fromIngest(ingest.SensitivityLevelCatalog())},
		{"expectation-kinds", "The kinds of expectation of a dataset, with the fields each takes.", fromIngest(ingest.ExpectationKinds())},
		{"link-conditions", "The conditions a mapping link can have.", plain(ingest.LinkConditions(), nil)},
		{"objective-kinds", "The kinds of objective (applies_to is the kinds of target each can be about).", objKinds},
		{"alert-rule-kinds", "The kinds of alert rule and whether the server detects them yet.", ruleKinds},
		{"severities", "The severities of an objective and of an alert rule.", sev},
		{"definition-error-codes", "The codes of the problems a check of a document gives, with what each means and the keys of its params.", codes},
	}
	return cs
}

// CatalogNames are the names of Catalogs, sorted, as the contract lists them.
func CatalogNames() []string {
	var out []string
	for _, c := range Catalogs() {
		out = append(out, c.Name)
	}
	sort.Strings(out)
	return out
}
