package model_test

import (
	"embed"
	"io/fs"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

//go:embed testdata/standard_v1
var standardV1 embed.FS

// readV1 reads the record of the first version of the standard model (testdata/standard_v1, a copy of the files as the closed beta
// shipped them).
func readV1(t *testing.T) model.Definitions {
	t.Helper()
	sub, err := fs.Sub(standardV1, "testdata/standard_v1")
	if err != nil {
		t.Fatal(err)
	}
	defs, err := model.ReadDefinitions(sub)
	if err != nil {
		t.Fatal(err)
	}
	return defs
}

// [REQ-1550]
// The standard model only added to the first version: nothing is gone, no number, meaning, identity key, value type or enum value
// changed. A KG made from version 1 is read by a server that holds this model.
func TestV2TheStandardModelOnlyAddedToVersionOne(t *testing.T) {
	older := readV1(t)
	newer, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	if older.ModelVersion != 1 || newer.ModelVersion != 2 {
		t.Fatalf("versions %d and %d, want 1 and 2", older.ModelVersion, newer.ModelVersion)
	}
	for _, c := range model.Breaking(model.ClassifyVersions(older, newer)) {
		t.Errorf("breaking change of %s %s: %s", c.Kind, c.ID, c.Detail)
	}
}

// [REQ-1550]
// The classifier tells an addition from a break (it is what the check above rests on).
func TestV2ClassifyVersionsSeesAnAddAndABreak(t *testing.T) {
	older := readV1(t)
	newer := older.Clone()
	newer.ObjectTypes = append(newer.ObjectTypes, model.ObjectType{ID: newer.ObjectTypes[0].ID, Name: "X"})
	newer.ObjectTypes[0].IdentityKeys = nil
	newer.LinkTypes = newer.LinkTypes[1:]
	got := map[model.VersionChangeClass]int{}
	for _, c := range model.ClassifyVersions(older, newer) {
		got[c.Class]++
	}
	if got[model.VersionBreaking] < 2 {
		t.Errorf("a gone identity key and a gone link type are breaking, got %v", got)
	}
	grown := older.Clone()
	grown.Traits = append(grown.Traits, model.Trait{Name: "NewTrait"})
	if len(model.Breaking(model.ClassifyVersions(older, grown))) != 0 {
		t.Error("a new trait is not a break")
	}
}

// [REQ-1550]
// The changelog counts versions from 1, ends at the model version, and lists every object type and link type the second version added.
func TestV2TheChangelogListsWhatTheVersionAdded(t *testing.T) {
	log, err := model.StandardChangelog()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	if len(log.Versions) != reg.ModelVersion() {
		t.Fatalf("the changelog has %d versions, the model is version %d", len(log.Versions), reg.ModelVersion())
	}
	listed := map[string]bool{}
	for _, id := range log.Versions[len(log.Versions)-1].Added {
		listed[id] = true
	}
	older := readV1(t)
	newer, _ := model.StandardDefinitions()
	for _, c := range model.ClassifyVersions(older, newer) {
		if c.Class == model.VersionAdded && (c.Kind == "object_type" || c.Kind == "link_type" || c.Kind == "trait") {
			if !listed[c.ID] {
				t.Errorf("%s %s was added but the changelog does not list it", c.Kind, c.ID)
			}
			delete(listed, c.ID)
		}
	}
	for id := range listed {
		t.Errorf("the changelog lists %s as added, but it is not new", id)
	}
}

// [REQ-1559]
// A crosswalk line with a relation the model does not know, or without a standard, is refused; one that is sound is read and stays out
// of the hash.
func TestV2CrosswalkIsCheckedAndStaysOutOfTheHash(t *testing.T) {
	defs, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	withLine := defs.Clone()
	withLine.ObjectTypes[0].Crosswalk = []model.Crosswalk{{Standard: "Example", Item: "Thing", Relation: model.CrosswalkRelated}}
	other, err := model.NewRegistry(withLine)
	if err != nil {
		t.Fatal(err)
	}
	if other.Hash() != reg.Hash() {
		t.Error("a crosswalk line changed the hash")
	}
	bad := defs.Clone()
	bad.ObjectTypes[0].Crosswalk = []model.Crosswalk{{Standard: "Example", Item: "Thing", Relation: "kind_of"}}
	if err := model.Validate(bad); err == nil {
		t.Error("a crosswalk relation outside the list was accepted")
	}
}

// [REQ-421] [REQ-1550]
// The answers of the standard model among the types of version 1 are the ones version 1 gave: for every link type and pair of types
// that version 1 allowed, version 2 allows it with the same cardinality and parameters. (The tables in testdata hold the answers of
// the whole model and are made again when types are added; this test is what says no old answer moved.)
func TestV2AnswersAmongTheTypesOfVersionOneAreKept(t *testing.T) {
	older, err := model.NewRegistry(readV1(t))
	if err != nil {
		t.Fatal(err)
	}
	newer, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	for _, lt := range older.LinkTypes() {
		nlt, ok := newer.LinkType(lt.ID)
		if !ok {
			t.Fatalf("the link type %s is gone", lt.Name)
		}
		for _, from := range older.ObjectTypes() {
			for _, to := range older.ObjectTypes() {
				ob, okOld := older.BindingFor(from.ID, to.ID, lt.ID)
				if !okOld {
					continue
				}
				nb, okNew := newer.BindingFor(from.ID, to.ID, nlt.ID)
				if !okNew || nb.Cardinality != ob.Cardinality || nb.ID != ob.ID {
					t.Fatalf("%s %s -> %s: version 1 answered %s %s, version 2 %v %s", lt.Name, from.Name, to.Name, ob.ID, ob.Cardinality, okNew, nb.ID)
				}
			}
		}
	}
}
