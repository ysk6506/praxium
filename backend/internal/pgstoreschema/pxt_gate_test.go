package pgstoreschema

import (
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"testing"
)

const pxtOrgDoc = model.OrgNumberBase + 41

// pxtOrgModel is the standard model with an organisation property on PhysicalServer. An organisation property is never volatile
// (a property that changes all the time comes with flow ingestion), so it lives in the document of the rows.
func pxtOrgModel(t *testing.T, base *model.Registry) *model.Registry {
	t.Helper()
	doc := pgstorerig.SxProp(t, "pr.org.physical_server.pxt_owner", "org.pxt_owner", pxtOrgDoc, "vt.string", model.ChangeSlow)
	reg, errs := model.ComposeRegistry(base.Definitions(), []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.physical_server", []model.Property{doc})})
	if len(errs) > 0 {
		t.Fatalf("the model with the organisation properties: %v", errs)
	}
	return reg
}

// pxtAttr is an attribute of a row that a source gave.
func pxtAttr(v any) graph.Attr {
	return graph.Attr{Value: v, Grade: model.GradeFact, Basis: model.BasisConfigured, SourceTime: "2030-01-01T00:00:00Z", SourceRef: "pxt"}
}
