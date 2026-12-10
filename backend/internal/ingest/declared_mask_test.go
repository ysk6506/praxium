package ingest

import "testing"

// [REQ-1233]
// A sample of a source gives the values of a column only if the definition declares it open: a column declared restricted or confidential is left out, a
// column the definition does not declare is shown while no column of the dataset declares anything (a draft to be read) and left out once the dataset
// sorts its columns, and a column with a secret's name is never shown.
func TestASampleShowsOnlyTheColumnsTheDefinitionDeclaresOpen(t *testing.T) {
	ds := Dataset{Columns: []Column{
		{Name: "hostname", Sensitivity: "open"},
		{Name: "owner_email", Sensitivity: "restricted"},
		{Name: "serial", Sensitivity: "confidential"},
	}}
	for name, want := range map[string]bool{
		"hostname":    true,
		"owner_email": false,
		"serial":      false,
		"rack":        false, // not declared, in a dataset that declares some
		"db_password": false, // a secret's name, whatever is declared
	} {
		if got := ds.ColumnShown(name); got != want {
			t.Errorf("column %s shown = %v, want %v", name, got, want)
		}
	}
	draft := Dataset{Columns: []Column{{Name: "hostname"}, {Name: "rack"}}}
	if !draft.ColumnShown("hostname") || !draft.ColumnShown("rack") || !draft.ColumnShown("unlisted") {
		t.Error("a draft that declares nothing is shown")
	}
	if draft.ColumnShown("api_token") {
		t.Error("a secret's name is never shown")
	}

	rows := []map[string]string{{"hostname": "h1", "owner_email": "a@example.test", "serial": "S1", "rack": "r1"}, {"hostname": "h2", "owner_email": "", "serial": "S2"}}
	if !MaskDeclared(ds, rows) {
		t.Fatal("something was left out")
	}
	if rows[0]["hostname"] != "h1" || rows[0]["owner_email"] != MaskedValue || rows[0]["serial"] != MaskedValue || rows[0]["rack"] != MaskedValue || rows[1]["serial"] != MaskedValue {
		t.Errorf("the rows: %v", rows)
	}
	if rows[1]["owner_email"] != "" {
		t.Errorf("an empty value stays empty: %v", rows[1])
	}
	open := []map[string]string{{"hostname": "h1"}}
	if MaskDeclared(ds, open) {
		t.Error("nothing to leave out")
	}
}
