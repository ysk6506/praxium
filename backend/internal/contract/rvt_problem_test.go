package contract

import (
	"strings"
	"testing"
)

// [REQ-812]
// The catalogue has the code of a filter on a deprecated attribute, a refusal of the input; the contract lists it and the
// value of an attribute says whether its property is deprecated.
func TestRvtTheCodeOfAFilterOnADeprecatedAttribute(t *testing.T) {
	p, ok := LookupProblem("invalid_input.filter_field_deprecated")
	if !ok || p.Group != "invalid_input" || p.Status != 400 || !strings.Contains(p.Meaning, "deprecated") {
		t.Fatalf("the code: %+v %v", p, ok)
	}
	doc := OpenAPI()
	if !strings.Contains(string(doc), `"invalid_input.filter_field_deprecated"`) || !strings.Contains(Describe(doc), "operations") || Describe([]byte("x")) != "unreadable contract" {
		t.Errorf("the contract: %s", Describe(doc))
	}
	raw, ok := loadDoc(t).Schema("AttributeValue")
	props, _ := raw.(map[string]any)["properties"].(map[string]any)
	if !ok || props["deprecated"] == nil {
		t.Errorf("the value of an attribute has deprecated: %v", props)
	}
}
