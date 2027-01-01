package defkinds

import (
	"slices"
	"testing"
)

// [REQ-1526]
// A field the form does not have is refused, and a field that is going away is told as a notice beside the problems and refuses nothing.
func TestAnUnknownFieldIsRefusedAndADeprecatedOneIsANotice(t *testing.T) {
	body := []byte(`{"feeds":[],"colour":"red"}`)
	problems, ok := Check("mapping", body)
	refused := false
	for _, p := range problems {
		refused = refused || p.Pointer == "/colour" && p.Code == "definition.unknown_field"
	}
	if !ok || !refused {
		t.Errorf("a field the form does not have: %+v", problems)
	}
	if got := Notices("mapping", body); len(got) != 0 {
		t.Errorf("notices with no deprecated field: %+v", got)
	}
	deprecatedFields["mapping"] = []Deprecated{{Pointer: "/feeds", Use: "inputs"}}
	t.Cleanup(func() { delete(deprecatedFields, "mapping") })
	got := Notices("mapping", body)
	if len(got) != 1 || got[0].Pointer != "/feeds" || got[0].Code != "definition.deprecated_field" || got[0].Params["use"] != "inputs" {
		t.Errorf("the notice of a field that is going away: %+v", got)
	}
	if after, _ := Check("mapping", body); len(after) != len(problems) {
		t.Errorf("a deprecated field changed what the check refuses: %+v", after)
	}
}

// [REQ-1527]
// The catalogue of the kinds of definition says for each the newest version of its form the server writes and the versions it reads.
func TestTheCatalogOfKindsSaysTheVersionsOfEachForm(t *testing.T) {
	for _, c := range Catalogs() {
		if c.Name != "definition-kinds" {
			continue
		}
		if len(c.Items) != len(Kinds()) {
			t.Fatalf("%d of %d kinds are in the catalogue", len(c.Items), len(Kinds()))
		}
		for _, it := range c.Items {
			readable, _ := it.Attributes["readable_versions"].([]int)
			if it.Attributes["schema_version"] != SchemaVersion || !slices.Contains(readable, SchemaVersion) {
				t.Errorf("%s: %v", it.ID, it.Attributes)
			}
		}
		return
	}
	t.Fatal("there is no catalogue of the kinds of definition")
}
