package ingest

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-1921]
// The reason a column is left out of the raw records depends on how far the reader may read: a column declared above the limit is left out for a reader
// below it and shown at it, a column nobody judged and a column with a secret's name are left out at every level, and the reader of the lowest level sees what
// a sample shows.
func TestWfbTheReasonAColumnIsLeftOutFollowsTheLimitOfTheReader(t *testing.T) {
	ds := Dataset{Columns: []Column{
		{Name: "asset_id", Sensitivity: "open"}, {Name: "rack", Sensitivity: "restricted"}, {Name: "owner", Sensitivity: "confidential"}, {Name: "memo"},
	}}
	for _, c := range []struct {
		name    string
		ceiling model.Sensitivity
		want    string
	}{
		{"asset_id", model.SensitivityOpen, ""},
		{"rack", model.SensitivityOpen, MaskAboveLimit},
		{"rack", model.SensitivityRestricted, ""},
		{"owner", model.SensitivityRestricted, MaskAboveLimit},
		{"owner", model.SensitivityConfidential, ""},
		{"memo", model.SensitivityConfidential, MaskUndeclared},
		{"api_token", model.SensitivityConfidential, MaskSecretName},
	} {
		if got := ds.ColumnMask(c.name, c.ceiling); got != c.want {
			t.Errorf("%s at %s: %q, want %q", c.name, c.ceiling, got, c.want)
		}
	}
	for _, c := range ds.Columns {
		if ds.ColumnShown(c.Name) != (ds.ColumnMask(c.Name, model.SensitivityOpen) == "") {
			t.Errorf("the sample and the lowest level disagree on %s", c.Name)
		}
	}
}
