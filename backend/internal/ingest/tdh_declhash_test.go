package ingest

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The fingerprint of the declaration of a dataset that reads through steps and passes values and columns through transforms (ADR-0251). Every helper
// here begins with tdh. The names and the addresses are made up.

const tdhSource = `{"id":"src_tdh","adapter":"http","connection":{"base_url":"https://api.example.test/v1","auth":{"kind":"none"}},"datasets":[
 {"id":"ds_vm","steps":[{"id":"systems","request":{"path":"/Systems"},"items":"Members"},
  {"id":"vm","from":{"values":{"id":"link"},"transform":{"id":["last_segment"]}},"request":{"path":"/detail/{from.id}"},"items":"items"}],
  "natural_key":["mfr","serial"],"columns":[{"name":"mfr","value":"Zorvane"},{"name":"serial","paths":["serial"],"transform":["trim"]},{"name":"sys","paths":["^.id"]}]}]}`

const tdhMapping = `{"feeds":[{"id":"f_vm","dataset":"ds_vm","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
 "attributes":[{"attribute":"name","column":"serial"}],
 "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`

func tdhHash(t *testing.T, source string) string {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	src, err := ParseAdapterSource(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseMapping(strings.NewReader(tdhMapping))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := CompileScale(reg, src, m)
	if err != nil {
		t.Fatal(err)
	}
	h, ok := plan.DeclarationHash("ds_vm")
	if !ok {
		t.Fatal("the dataset has no fingerprint")
	}
	return string(h)
}

// [REQ-1822]
// The fingerprint of a declaration changes when only a transform of a column changes, a transform of the values a step takes, the values it takes, or
// where the records of the step it reads are, and it does not change when only a label does.
func TestTdhTheFingerprintFollowsTheTransformsAndTheStepsThatDecideTheCells(t *testing.T) {
	base := tdhHash(t, tdhSource)
	if again := tdhHash(t, tdhSource); again != base {
		t.Fatal("the fingerprint of the same declaration is not the same")
	}
	for name, c := range map[string]struct{ from, to string }{
		"a transform of a column that is another":   {`"transform":["trim"]`, `"transform":["upper"]`},
		"a transform of a column that is taken off": {`,"transform":["trim"]`, ``},
		"a transform of the values a step takes":    {`"transform":{"id":["last_segment"]}`, `"transform":{"id":["last_segment","lower"]}`},
		"the transform of the values taken off":     {`,"transform":{"id":["last_segment"]}`, ``},
		"the values a step takes":                   {`"values":{"id":"link"}`, `"values":{"id":"other"}`},
		"where the records of the step are":         {`"items":"items"}]`, `"items":"things"}]`},
	} {
		if got := tdhHash(t, strings.Replace(tdhSource, c.from, c.to, 1)); got == base {
			t.Errorf("%s: the fingerprint did not change", name)
		}
	}
	for name, c := range map[string]struct{ from, to string }{
		"a label": {`"id":"ds_vm",`, `"id":"ds_vm","name":"a label",`},
		"the path of a request that decides no cell": {`"path":"/detail/{from.id}"`, `"path":"/detail/{from.id}/x"`},
	} {
		if got := tdhHash(t, strings.Replace(tdhSource, c.from, c.to, 1)); got != base {
			t.Errorf("%s: the fingerprint changed", name)
		}
	}
}

// [REQ-1822]
// Where no column reads a value the step took and no transform is on the values, the values a step takes decide no cell, so changing them leaves the
// fingerprint, and a source that was kept before keeps its revision when it is upgraded.
func TestTdhTheValuesATakenStepGivesNoCellAreNotPartOfTheFingerprint(t *testing.T) {
	plain := strings.Replace(strings.Replace(tdhSource, `,"transform":{"id":["last_segment"]}`, ``, 1), `,{"name":"sys","paths":["^.id"]}`, ``, 1)
	moved := strings.Replace(plain, `"values":{"id":"link"}`, `"values":{"id":"other"}`, 1)
	if tdhHash(t, plain) != tdhHash(t, moved) {
		t.Error("the values taken by a step that no cell holds are part of the fingerprint")
	}
}
