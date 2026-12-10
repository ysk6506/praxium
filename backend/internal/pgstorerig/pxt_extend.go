package pgstorerig

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"strings"
)

// pxtTargets are the targets of the organisation properties of the model at the limits: nine object types and the trait every type
// has, a hundred properties each (the most one overlay may add), a thousand in all (the most all overlays may add).
var PxtTargets = []struct{ kind, id string }{
	{model.TargetObjectType, "ot.physical_server"}, {model.TargetObjectType, "ot.rack"}, {model.TargetObjectType, "ot.site"},
	{model.TargetObjectType, "ot.virtual_machine"}, {model.TargetObjectType, "ot.cpu"}, {model.TargetObjectType, "ot.drive"},
	{model.TargetObjectType, "ot.fan"}, {model.TargetObjectType, "ot.firewall"}, {model.TargetObjectType, "ot.database"},
	{model.TargetTrait, "tr.common"},
}

var PxtKinds = []string{"vt.string", "vt.integer", "vt.number", "vt.boolean", "vt.time"}

var PxtGrades = []model.Sensitivity{model.SensitivityOpen, model.SensitivityRestricted, model.SensitivityConfidential}

// pxtOrgOf is the standard model with per properties on each of the first targets of pxtTargets, numbered from OrgNumberBase.
func PxtOrgOf(t TB, targets, per int) pgstore.SchemaModel {
	t.Helper()
	std, err := model.StandardDefinitions()
	NoErr(t, "the standard definitions", err)
	var items []model.Overlay
	no := model.OrgNumberBase
	for i, target := range PxtTargets[:targets] {
		props := make([]model.Property, 0, per)
		for j := 0; j < per; j++ {
			name := fmt.Sprintf("pxt_%d_%d", i, j)
			p := SxProp(t, "pr.org."+strings.TrimPrefix(target.id, "ot.")+"."+name, "org."+name, no, PxtKinds[(i+j)%len(PxtKinds)], model.ChangeSlow)
			p.Sensitivity = PxtGrades[j%len(PxtGrades)]
			props = append(props, p)
			no++
		}
		items = append(items, model.NewOverlay(target.kind, target.id, props))
	}
	reg, errs := model.ComposeRegistry(std, items)
	if len(errs) > 0 {
		t.Fatalf("the model with %d organisation properties: %v", targets*per, errs)
	}
	search, err := pgschema.DefaultSearchSet(reg)
	NoErr(t, "the search set", err)
	return pgstore.SchemaModel{Registry: reg, Search: search, WithStats: true}
}
