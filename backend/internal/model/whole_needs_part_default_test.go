package model_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The six bindings of a group that is part of a device allow only hard today. The model checks and the order of the values already
// carry what turning them to "hard or none, none by default" needs, so that change is a change of the model file alone. This
// test makes the change in a copy of the model: the default is read, a stated hard is kept, and the model hash tells it.
// [REQ-423]
func TestAGroupPartOfADeviceCanDefaultToNoneByTheBindingAlone(t *testing.T) {
	std, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{"bd.part_of.redundancy_group.physical_server", "bd.part_of.redundancy_group.chassis", "bd.part_of.redundancy_group.network_device",
		"bd.part_of.ha_pair.storage_array", "bd.part_of.redundancy_group.storage_array", "bd.part_of.raid_group.storage_array"}
	d, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for i := range d.LinkTypes {
		for j := range d.LinkTypes[i].Bindings {
			b := &d.LinkTypes[i].Bindings[j]
			for _, id := range ids {
				if b.ID.String() != id {
					continue
				}
				found++
				if got := b.ParamConstraints["whole_needs_part"]; len(got) != 1 || got[0] != "hard" {
					t.Fatalf("%s allows %v today", id, got)
				}
				b.ParamConstraints = map[string][]string{"whole_needs_part": {"hard", "none"}}
				b.ParamDefaults = map[string]string{"whole_needs_part": "none"}
			}
		}
	}
	if found != len(ids) {
		t.Fatalf("found %d of the %d bindings", found, len(ids))
	}
	reg, err := model.NewRegistry(d)
	if err != nil {
		t.Fatalf("the model with the six bindings turned: %v", err)
	}
	if reg.Hash() == std.Hash() {
		t.Errorf("the model hash did not change")
	}
	group, server, lt := otID("ot.ha_pair"), otID("ot.physical_server"), ltID("lt.part_of")
	if p, ok := reg.ParamsFor(group, server, lt, nil); !ok || p.WholeNeedsPart != "none" {
		t.Errorf("a group that is part of a server takes %+v %v, want none", p, ok)
	}
	if p, _ := reg.ParamsFor(group, server, lt, map[string]string{"whole_needs_part": "hard"}); p.WholeNeedsPart != "hard" {
		t.Errorf("a stated hard is not kept: %+v", p)
	}
	if p, _ := reg.ParamsFor(group, server, lt, map[string]string{"whole_needs_part": "soft"}); p.WholeNeedsPart != "none" {
		t.Errorf("a stated soft is not allowed and is not taken: %+v", p)
	}
}
