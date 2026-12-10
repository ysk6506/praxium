package pgstorerig

import (
	"github.com/ysk6506/praxium/backend/internal/model"
)

const PxtOrgDoc = model.OrgNumberBase + 41

// pxtOrgModel is the standard model with an organisation property on PhysicalServer. An organisation property is never volatile
// (a property that changes all the time comes with flow ingestion), so it lives in the document of the rows.
func PxtOrgModel(t TB, base *model.Registry) *model.Registry {
	t.Helper()
	doc := SxProp(t, "pr.org.physical_server.pxt_owner", "org.pxt_owner", PxtOrgDoc, "vt.string", model.ChangeSlow)
	reg, errs := model.ComposeRegistry(base.Definitions(), []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.physical_server", []model.Property{doc})})
	if len(errs) > 0 {
		t.Fatalf("the model with the organisation properties: %v", errs)
	}
	return reg
}
