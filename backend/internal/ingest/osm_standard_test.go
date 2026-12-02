package ingest_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// osmOrgRegistry is the standard model with one organization property on the physical server.
func osmOrgRegistry(t *testing.T) *model.Registry {
	t.Helper()
	defs, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	id, err := kernel.ParseID[model.PropertyKind]("pr.org.physical_server.osm_team")
	if err != nil {
		t.Fatal(err)
	}
	vt, err := kernel.ParseID[model.ValueTypeKind]("vt.string")
	if err != nil {
		t.Fatal(err)
	}
	p := model.Property{ID: id, AttrNo: 100000, Name: "org.osm_team", ValueType: vt, ChangeClass: model.ChangeSlow}
	reg, errs := model.ComposeRegistry(defs, []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.physical_server", []model.Property{p})})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	return reg
}

// [REQ-998]
// The first closed beta takes the standard model only (ADR-0139): a model with organization properties is refused with a code of its own
// and the words a person reads, as a setting; the standard model and no model pass.
func TestOsmAModelWithOrganizationPropertiesIsRefusedAsASetting(t *testing.T) {
	std, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	if err := ingest.RequireStandardModel(std); err != nil {
		t.Errorf("the standard model: %v", err)
	}
	if err := ingest.RequireStandardModel(nil); err != nil {
		t.Errorf("no model: %v", err)
	}
	err = ingest.RequireStandardModel(osmOrgRegistry(t))
	if kernel.CodeOf(err) != ingest.CodeModelNotStandard || !strings.Contains(err.Error(), "has organization properties") ||
		!strings.Contains(err.Error(), "the first closed beta uses the standard model only") {
		t.Fatalf("a model with organization properties: %v", err)
	}
	if class, code := ingest.ClassifyRunError(err); class != ingest.EndConfig || code != string(ingest.CodeModelNotStandard) {
		t.Errorf("the refusal is a setting with its code: %s %s", class, code)
	}
}
