package defkinds

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/savedquery"
)

// roots are the types that have a name of their own in the contract.
func roots() map[reflect.Type]string {
	return map[reflect.Type]string{
		reflect.TypeOf(ingest.Source{}):            "SourceBody",
		reflect.TypeOf(ingest.Mapping{}):           "MappingBody",
		reflect.TypeOf(model.Overlay{}):            "TypeOverlayBody",
		reflect.TypeOf(model.OrgModelOverlay{}):    "TypeOverlayInput",
		reflect.TypeOf(savedquery.EdgeDoc{}):       "EdgeDefinitionBody",
		reflect.TypeOf(observe.ObjectiveDoc{}):     "ObjectiveBody",
		reflect.TypeOf(alert.RuleDoc{}):            "AlertRuleBody",
		reflect.TypeOf(duplicates.ExceptionsDoc{}): "IdentityExceptionsBody",
	}
}

// skipped are the fields of a Go type that a document does not have in the form a screen reads or writes it.
var skipped = map[string]bool{
	"model.Property.namespace":                true, // an organization property has the namespace org and the body does not write it
	"duplicates.ExceptionRow.key_assignments": true, // read only to refuse it: the field is not taken any more (ADR-0266)
}

// SchemaResult is what Schemas makes: the components, the fields that no comment and no rule describes, and the rules that name no field.
type SchemaResult struct {
	Schemas map[string]any
	Missing []string
	Stale   []string
}

// Schemas makes the components of the contract for the documents of the kinds from the Go types that read them. The descriptions are the comments of
// the types, so the source of the packages has to be there.
func Schemas() SchemaResult {
	g := newGenerator(allRules(), skipped, roots())
	for _, t := range []reflect.Type{reflect.TypeOf(ingest.Source{}), reflect.TypeOf(ingest.Mapping{}), reflect.TypeOf(model.OrgModelOverlay{}), reflect.TypeOf(model.Overlay{}),
		reflect.TypeOf(savedquery.EdgeDoc{}), reflect.TypeOf(observe.ObjectiveDoc{}), reflect.TypeOf(alert.RuleDoc{}), reflect.TypeOf(duplicates.ExceptionsDoc{})} {
		g.component(t)
	}
	return SchemaResult{Schemas: g.out, Missing: g.missing, Stale: g.staleRules()}
}

func allRules() map[string]rule {
	out := map[string]rule{}
	for _, set := range []map[string]rule{ingestRules(), modelRules(), observeRules(), duplicateRules()} {
		for k, v := range set {
			if _, dup := out[k]; dup {
				panic("defkinds: two rules for " + k)
			}
			out[k] = v
		}
	}
	return out
}

// strs makes a rule list of names.
func strs(list ...string) []string { return list }

var _ = strings.TrimSpace

// PartPath is where the generated part of the contract is kept, from the root of the module.
const PartPath = "internal/contract/openapi/parts/36-schemas-definition-bodies.json"

// Part is the generated part of the contract: the components of the documents of the kinds. `praxium contract defschemas` writes it and a test
// holds the committed file to what the code makes of it.
func Part() ([]byte, error) {
	r := Schemas()
	if len(r.Missing) > 0 || len(r.Stale) > 0 {
		return nil, fmt.Errorf("fields without a description: %v; rules that name no field: %v", r.Missing, r.Stale)
	}
	return marshalSchemas(r.Schemas)
}
