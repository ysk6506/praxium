package ingestsvc_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// svcModelOfSetups is the model the setups of the env give from now on.
func svcModelOfSetups(e *svcEnv, reg *model.Registry) {
	e.src.mu.Lock()
	defer e.src.mu.Unlock()
	e.src.reg = reg
}

// [REQ-998]
// A start whose definitions have organization properties is refused before the KG main is made or a run is opened, with the code of the
// core and as a setting (the first closed beta takes the standard model only, ADR-0139), and never with the words of the store. The same
// start on the standard model goes.
func TestSvcAStartOnAModelWithOrgPropertiesIsRefusedBeforeMainIsMade(t *testing.T) {
	e := svcOpenEmpty(t)
	e.svcDefineSmall("src_s")
	defs, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	id, err := kernel.ParseID[model.PropertyKind]("pr.org.physical_server.svc_team")
	if err != nil {
		t.Fatal(err)
	}
	vt, err := kernel.ParseID[model.ValueTypeKind]("vt.string")
	if err != nil {
		t.Fatal(err)
	}
	p := model.Property{ID: id, AttrNo: 100000, Name: "org.svc_team", ValueType: vt, ChangeClass: model.ChangeSlow}
	org, errs := model.ComposeRegistry(defs, []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.physical_server", []model.Property{p})})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	svcModelOfSetups(e, org)
	s, _ := e.svcService("srv-a", nil)
	_, err = s.Start(e.ctx, graph.MainAlias, "src_s", nil)
	if !svcCodeIs(err, ingest.CodeModelNotStandard) || ingestsvc.ClassOf(err) != ingest.EndConfig || strings.Contains(err.Error(), "is not the model the server holds") {
		t.Fatalf("a start on a model with organization properties: %v", err)
	}
	if n := e.svcInt(`SELECT count(*) FROM kg_catalog`); n != 0 {
		t.Errorf("%d KGs made for a refused start", n)
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run`); n != 0 {
		t.Errorf("%d runs opened for a refused start", n)
	}
	svcModelOfSetups(e, e.reg)
	if _, err := s.Start(e.ctx, graph.MainAlias, "src_s", nil); err != nil {
		t.Fatalf("the standard model: %v", err)
	}
}
