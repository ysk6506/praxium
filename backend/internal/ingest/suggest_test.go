package ingest

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

func sgSource(t *testing.T) Source {
	t.Helper()
	s, err := ParseSource(strings.NewReader(sourceJSON))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// [REQ-227]
// The suggestion for a dataset and an object type follows the fixed rules: the same name, a name the path of the column gives, and the
// identity keys of the type whose properties all have a column. The same input gives the same answer.
func TestSuggestMappingGivesAttributesAndIdentityByTheNamesOfTheColumns(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	got, err := SuggestMapping(reg, sgSource(t), "ds_servers", "PhysicalServer")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"manufacturer": "manufacturer", "serial_number": "serial", "power_state": "power_state"}
	for _, a := range got.Attributes {
		if col, ok := want[a.Attribute]; ok {
			if a.Column != col || a.Score < SuggestMinScore || len(a.Reasons) == 0 {
				t.Errorf("attribute %+v, want the column %s", a, col)
			}
			delete(want, a.Attribute)
		}
	}
	if len(want) != 0 {
		t.Errorf("no suggestion for %v in %+v", want, got.Attributes)
	}
	var key *IdentitySuggestion
	for i, s := range got.Identity {
		if s.Key == "properties manufacturer + serial_number" {
			key = &got.Identity[i]
		}
	}
	if key == nil || len(key.Components) != 2 || key.Components[1] != (IdentityComponent{Property: "serial_number", Column: "serial"}) {
		t.Fatalf("identity %+v", got.Identity)
	}
	if !contains(got.Unmatched, "rack_asset_id") || contains(got.Unmatched, "serial") {
		t.Errorf("unmatched columns %v", got.Unmatched)
	}
	if again, _ := SuggestMapping(reg, sgSource(t), "ds_servers", "PhysicalServer"); len(again.Attributes) != len(got.Attributes) || again.Identity[0].Key != got.Identity[0].Key {
		t.Error("the same input gave another answer")
	}
}

// [REQ-227]
// A name that is a few letters off, or that holds the other, is a weaker suggestion than the same name; a name that has nothing to do with
// the attribute is none. A dataset or a type that does not exist is refused with the words of what was named.
func TestSuggestMappingScoresNearNamesLowerAndRefusesWhatDoesNotExist(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		column, name string
		alias        bool
		want         int
	}{{"Serial_No", "serial_no", false, ScoreSameName}, {"serial-no", "serial_no", true, ScoreAlias}, {"serial_number_text", "serial_number", false, ScoreContains},
		{"manufactuer", "manufacturer", false, ScoreNear}, {"rack", "serial_number", false, 0}} {
		if got, _ := nameScore(c.column, c.name, c.alias); got != c.want {
			t.Errorf("nameScore(%q, %q) = %d, want %d", c.column, c.name, got, c.want)
		}
	}
	src := sgSource(t)
	if _, err := SuggestMapping(reg, src, "ds_nope", "PhysicalServer"); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Errorf("a dataset that does not exist: %v", err)
	}
	if _, err := SuggestMapping(reg, src, "ds_servers", "PhysicalServr"); kernel.CodeOf(err) != kernel.CodeInvalidValue || !strings.Contains(err.Error(), "PhysicalServer") {
		t.Errorf("a type that does not exist: %v", err)
	}
}
