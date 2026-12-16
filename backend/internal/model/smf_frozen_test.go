package model_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The standard model has the version, hash and numbers of the second version (ADR-0243). REQ-999 (frozen for the closed beta) was lifted
// by the product owner: a KG follows a change of its model (ADR-0142), so the model grows, by adding only (v2_additive_test.go checks
// that against the record of version 1). A change of these values goes with a decision record and a new entry in model_changelog.json.
const (
	smfModelVersion = 2
	smfHash         = "70830a2abd83ec1220d353a7754ecf9fd26759622bdc91c0fc83f3bd435211b5"
	smfNumbering    = "82eb6c17129edf0b38a31c5f4c1490334022f58b23b7d56d381b8f632938c014"
)

const smfWhy = "the standard model changed: a new version needs a decision record, an entry in model_changelog.json and only additions " +
	"to the version before (ADR-0243, REQ-1550). Update smfModelVersion, smfHash and smfNumbering with it"

// [REQ-1550]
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

// [REQ-1550]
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
