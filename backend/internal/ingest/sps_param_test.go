package ingest

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// needsLink is the link type of these tests: a server needs a cooling unit, with a property that sets the strength, which
// the standard model does not have yet (it is frozen for the closed beta, REQ-999). The binding allows only soft.
const needsLink = `{"id":"l_needs","link_type":"NEEDS_CDU","from":{"feed":"f_server","columns":["cdu_id"]},"to":{"feed":"f_cdu","columns":["asset_id"]},"condition":"same_key","basis":"observed"`

func spsRegistry(t *testing.T) *model.Registry {
	t.Helper()
	defs, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	lt, err := kernel.ParseID[model.LinkTypeKind]("lt.needs_cdu")
	if err != nil {
		t.Fatal(err)
	}
	pr, _ := kernel.ParseID[model.PropertyKind]("pr.needs_cdu.strength")
	bd, _ := kernel.ParseID[model.BindingKind]("bd.needs_cdu.server.cdu")
	vt, _ := kernel.ParseID[model.ValueTypeKind]("vt.enum")
	defs.LinkTypes = append(defs.LinkTypes, model.LinkType{ID: lt, Name: "NEEDS_CDU", Namespace: model.NamespaceStd, Meaning: model.MeaningRequires, Status: model.StatusActive,
		Properties: []model.Property{{ID: pr, Name: "strength", ValueType: vt, ChangeClass: model.ChangeSlow, EnumValues: []string{"hard", "soft"}, SetsParam: "strength"}},
		Bindings: []model.Binding{{ID: bd, From: model.Endpoint{Kind: model.EndpointType, Ref: "ot.physical_server"}, To: model.Endpoint{Kind: model.EndpointType, Ref: "ot.cdu"},
			Cardinality: model.CardManyToMany, ParamConstraints: map[string][]string{"strength": {"soft"}}, ParamDefaults: map[string]string{"strength": "soft"}}}})
	reg, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func spsRig(t *testing.T, attrs string, servers string) *rig {
	t.Helper()
	r := newRigOn(t, spsRegistry(t), laSource, laMapping(laLink(needsLink, attrs)))
	r.files["ds_racks"], r.files["ds_servers"], r.files["ds_vms"] = racksV1, laServersHeader+servers, vmsV1
	r.files["ds_cdus"], r.files["ds_hosts"], r.files["ds_mounts"] = laCdus, laHosts, "mount_id,mfr,serial_no,rack_asset_id,position_u,face\n"
	return r
}

// [REQ-437]
// A value the link states for a parameter is kept when the binding allows it. One outside the binding is left out of the
// link, the link is made, and the cell is told in a problem that says the value is worked out from the defaults.
func TestSpsAStatedParameterValueOutsideTheBindingIsLeftOutAndTheLinkIsMade(t *testing.T) {
	r := spsRig(t, `{"attribute":"strength","column":"face"}`, "SV1,sn100,Zorvane,RK1,on,,soft,CD1,,\nSV2,sn200,Zorvane,RK2,off,,hard,CD1,,\n")
	rep := r.run()
	if rep.Links != 2 || len(linksOf(r, "SV2")) != 1 {
		t.Fatalf("links %d: a value left out must not drop the link", rep.Links)
	}
	if v, ok := linkAttr(r, onlyLink(r, "SV1"), "strength"); !ok || v.Value != "soft" {
		t.Errorf("a value the binding allows: %+v", v)
	}
	if _, ok := linkAttr(r, onlyLink(r, "SV2"), "strength"); ok {
		t.Error("a value outside the binding was kept")
	}
	var told []string
	for _, p := range rep.Problems {
		if p.Kind == ProblemInvalidValue && strings.Contains(p.Reason, "worked out from the defaults") {
			told = append(told, p.Reason)
		}
	}
	if len(told) != 1 || !strings.Contains(told[0], `"hard"`) || !strings.Contains(told[0], "allowed: soft") {
		t.Fatalf("problems %+v", rep.Problems)
	}
}

// [REQ-437]
// A fixed value outside the binding is a mistake of the mapping and is refused when it is compiled, not row by row.
func TestSpsAFixedParameterValueOutsideTheBindingIsRefusedWhenTheMappingIsCompiled(t *testing.T) {
	reg := spsRegistry(t)
	s, err := ParseSource(strings.NewReader(laSource))
	if err != nil {
		t.Fatal(err)
	}
	for value, ok := range map[string]bool{"soft": true, "hard": false} {
		m, err := ParseMapping(strings.NewReader(laMapping(laLink(needsLink, `{"attribute":"strength","value":"`+value+`"}`))))
		if err != nil {
			t.Fatal(err)
		}
		_, err = Compile(reg, s, m)
		if ok != (err == nil) || (!ok && !strings.Contains(err.Error(), "allows")) {
			t.Errorf("fixed value %q: %v", value, err)
		}
	}
}
