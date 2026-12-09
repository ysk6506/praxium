package model_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

func p2pDefs(t *testing.T, binding string) (model.Definitions, *model.Binding) {
	t.Helper()
	d, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	for i := range d.LinkTypes {
		for j := range d.LinkTypes[i].Bindings {
			if d.LinkTypes[i].Bindings[j].ID.String() == binding {
				return d, &d.LinkTypes[i].Bindings[j]
			}
		}
	}
	t.Fatalf("the standard model has no binding %s", binding)
	return d, nil
}

// The point-to-point meaning is turned on for a binding, not for a link type, and only where a network port is joined to a
// network port: not for two devices that are neighbours, not for power. Turning it on is part of the model hash.
// [REQ-424]
func TestPointToPointIsOnlyForABindingOfNetworkPortToNetworkPort(t *testing.T) {
	base, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	baseReg, err := model.NewRegistry(base)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		binding string
		ok      bool
	}{
		{"bd.cabled_to.interface.interface", true},
		{"bd.adjacent_to.interface.interface", true},
		{"bd.adjacent_to.network_device.network_device", false},
		{"bd.terminates_at.cable.power_supply", false},
	} {
		d, b := p2pDefs(t, c.binding)
		b.PointToPoint = true
		reg, err := model.NewRegistry(d)
		if c.ok {
			if err != nil {
				t.Errorf("%s: %v", c.binding, err)
			} else if reg.Hash() == baseReg.Hash() {
				t.Errorf("%s: the model hash does not tell that point-to-point is on", c.binding)
			}
			continue
		}
		if kernel.CodeOf(err) != model.CodeBindingPointToPoint {
			t.Errorf("%s: %v, want %s", c.binding, err, model.CodeBindingPointToPoint)
		}
	}
}

// With nothing turned on the standard model hashes as before: the field is left out of the hash when it is off.
// [REQ-424]
func TestPointToPointOffLeavesTheStandardModelHash(t *testing.T) {
	a, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	d, b := p2pDefs(t, "bd.cabled_to.interface.interface")
	b.PointToPoint = false
	reg, err := model.NewRegistry(d)
	if err != nil {
		t.Fatal(err)
	}
	if reg.Hash() != a.Hash() {
		t.Errorf("a binding with point-to-point off changed the model hash")
	}
}
