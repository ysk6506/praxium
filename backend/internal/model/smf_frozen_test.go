package model_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The standard model is frozen for the first closed beta (ADR-0139). A KG in PostgreSQL is bound to the hash of the model it was made
// from (ADR-0085 decision 6): a release whose standard model has another hash leaves every KG already made closed (schema_mismatch), and
// nothing opens it again. Until a KG can follow a change of its model (after the beta), the standard model does not change; what an
// organization needs it adds as organization properties (kg-model.md 13.1, ADR-0050). Changing these values takes a new ADR that lists
// this test in amends_tests.
const (
	smfModelVersion = 1
	smfHash         = "2d42f2f343d9316bd8711733bc54fa0da17512cdd92315f65841568f9d74a6bf"
	smfNumbering    = "3b9b3505c4efd21ef3d90bce9ec8be956c87776868e622c9149f046342eb6f1e"
)

const smfWhy = "the standard model changed: the KGs in PostgreSQL made from it would no longer open (schema_mismatch), and nothing opens them " +
	"again. Until a KG follows a change of its model (after the beta), do not change the standard model; add what an organization needs " +
	"as organization properties (overlays, ADR-0050). ADR-0139"

// [REQ-999]
// The embedded standard model has the frozen model_version, model hash and hash of its numbers.
func TestSmfTheStandardModelKeepsTheVersionHashAndNumbersItHadForTheBeta(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	numbering, err := reg.NumberingHash()
	if err != nil {
		t.Fatal(err)
	}
	if reg.ModelVersion() != smfModelVersion || reg.Hash().String() != smfHash || numbering.String() != smfNumbering {
		t.Fatalf("%s\nmodel_version %d (frozen %d)\nhash %s (frozen %s)\nnumbers %s (frozen %s)", smfWhy,
			reg.ModelVersion(), smfModelVersion, reg.Hash(), smfHash, numbering, smfNumbering)
	}
}

// [REQ-999]
// Names, display names and descriptions are labels and stay out of the hash, so changing them is not stopped; a change of meaning is.
func TestSmfALabelOfTheStandardModelMayChangeAndAMeaningMayNot(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	defs := reg.Definitions()
	defs.ObjectTypes[0].Name = "SmfRenamedType"
	defs.ObjectTypes[0].Description = "a description written again"
	defs.ObjectTypes[0].DisplayNames = map[string]string{"ko": "다시 지은 이름"}
	relabeled, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	if relabeled.Hash() != reg.Hash() {
		t.Errorf("a new name, display name and description changed the hash: %s, not %s", relabeled.Hash(), reg.Hash())
	}
	defs.ModelVersion++
	moved, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	if moved.Hash() == reg.Hash() {
		t.Errorf("a new model_version kept the hash %s", reg.Hash())
	}
}
