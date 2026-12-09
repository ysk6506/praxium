package model_test

import (
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// dependsOn adds a link type of the meaning requires between servers, with a property that sets the strength.
func dependsOn(d *model.Definitions, mutate func(*model.LinkType, *model.Property)) {
	p := prop("pr.depends_on.strength", "strength", "vt.enum", model.ChangeSlow)
	p.EnumValues = []string{"hard", "soft"}
	p.SetsParam = "strength"
	p.AttrNo = 900
	lt := model.LinkType{ID: ltID("lt.depends_on"), Name: "DEPENDS_ON", Namespace: model.NamespaceStd, Meaning: model.MeaningRequires, Status: model.StatusActive,
		Bindings: []model.Binding{{ID: bdID("bd.depends_on.server.server"), From: typeEnd("ot.server"), To: typeEnd("ot.server"), Cardinality: model.CardManyToMany}}}
	if mutate != nil {
		mutate(&lt, &p)
	}
	lt.Properties = []model.Property{p}
	d.LinkTypes = append(d.LinkTypes, lt)
}

// [REQ-436]
// A property of a link type may set an enum parameter of its meaning; the rules of the definition are checked.
func TestSpsAPropertyThatSetsAParameterFollowsItsRules(t *testing.T) {
	d := baseline()
	dependsOn(&d, nil)
	if errs := model.Check(d); len(errs) != 0 {
		t.Fatalf("a property that sets strength was refused: %v", errs)
	}
	cases := []struct {
		name   string
		damage func(*model.LinkType, *model.Property)
		want   kernel.Code
	}{
		{"a parameter the meaning does not have", func(_ *model.LinkType, p *model.Property) { p.SetsParam = "whole_needs_part" }, model.CodeLinkMeaning},
		{"a parameter the link type fixes", func(l *model.LinkType, _ *model.Property) { l.MeaningParams = map[string]string{"strength": "hard"} }, model.CodeLinkMeaning},
		{"values that are not all of the parameter", func(_ *model.LinkType, p *model.Property) { p.EnumValues = []string{"hard"} }, model.CodeLinkMeaning},
		{"a required property", func(_ *model.LinkType, p *model.Property) { p.Required = true }, model.CodeLinkMeaning},
		{"a property that is not open", func(_ *model.LinkType, p *model.Property) { p.Sensitivity = model.SensitivityRestricted }, model.CodeLinkMeaning},
		{"an organization property", func(_ *model.LinkType, p *model.Property) { p.Namespace = model.NamespaceOrg; p.AttrNo = 0 }, model.CodeLinkMeaning},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			d := baseline()
			dependsOn(&d, tt.damage)
			if errs := model.Check(d); !hasCode(errs, tt.want) {
				t.Fatalf("Check() = %v, want a violation with code %s", errs, tt.want)
			}
		})
	}
	t.Run("a property of an object type", func(t *testing.T) {
		d := baseline()
		p := prop("pr.asset.mode2", "mode2", "vt.enum", model.ChangeSlow)
		p.EnumValues, p.SetsParam = []string{"hard", "soft"}, "strength"
		objectType(&d, "ot.asset").Properties = append(objectType(&d, "ot.asset").Properties, p)
		if errs := model.Check(d); !hasCode(errs, model.CodeLinkMeaning) {
			t.Fatalf("Check() = %v, want a violation with code %s", errs, model.CodeLinkMeaning)
		}
	})
	t.Run("two properties set the same parameter", func(t *testing.T) {
		d := baseline()
		dependsOn(&d, nil)
		lt := linkType(&d, "lt.depends_on")
		second := lt.Properties[0]
		second.ID, second.Name, second.AttrNo = prID("pr.depends_on.strength2"), "strength2", 901
		lt.Properties = append(lt.Properties, second)
		if errs := model.Check(d); !hasCode(errs, model.CodeLinkMeaning) {
			t.Fatalf("Check() = %v, want a violation with code %s", errs, model.CodeLinkMeaning)
		}
	})
}

// [REQ-436]
// sets_param is part of the hash only when it is set, so a model without one keeps the hash it had.
func TestSpsSetsParamChangesTheHashOnlyWhenSet(t *testing.T) {
	d := baseline()
	dependsOn(&d, nil)
	with, err := model.NewRegistry(d)
	if err != nil {
		t.Fatal(err)
	}
	linkType(&d, "lt.depends_on").Properties[0].SetsParam = ""
	without, err := model.NewRegistry(d)
	if err != nil {
		t.Fatal(err)
	}
	if with.Hash() == without.Hash() {
		t.Fatal("sets_param does not change the hash: a KG could not tell a model that reads it from one that does not")
	}
}

// [REQ-420] [REQ-437]
// The value a link states is read from its attribute, taken when the binding allows it, and left out when it does not.
func TestSpsAStatedValueIsTakenOnlyInsideWhatTheBindingAllows(t *testing.T) {
	d := baseline()
	dependsOn(&d, nil)
	lt := linkType(&d, "lt.depends_on")
	lt.Bindings = append(lt.Bindings, model.Binding{ID: bdID("bd.depends_on.rack.rack"), From: typeEnd("ot.rack"), To: typeEnd("ot.rack"),
		Cardinality: model.CardManyToMany, ParamConstraints: map[string][]string{"strength": {"soft"}}, ParamDefaults: map[string]string{"strength": "soft"}})
	reg, err := model.NewRegistry(d)
	if err != nil {
		t.Fatal(err)
	}
	dep, _ := reg.LinkTypeByName("DEPENDS_ON")
	free, _ := reg.BindingFor(otID("ot.server"), otID("ot.server"), dep.ID)
	narrow, _ := reg.BindingFor(otID("ot.rack"), otID("ot.rack"), dep.ID)
	no := dep.Properties[0].AttrNo
	written := model.WrittenParams(dep, map[int]string{no: "soft"})
	if written["strength"] != "soft" {
		t.Fatalf("WrittenParams = %v, want strength soft", written)
	}
	if model.WrittenParams(dep, map[int]string{12345: "soft"}) != nil {
		t.Fatal("an attribute that sets no parameter gave a value")
	}
	for _, c := range []struct {
		name   string
		b      model.Binding
		value  string
		allow  bool
		result string
	}{
		{"free binding takes soft", free, "soft", true, "soft"},
		{"free binding takes hard", free, "hard", true, "hard"},
		{"narrow binding refuses hard and uses its default", narrow, "hard", false, "soft"},
		{"a value that is no value of the parameter", free, "firm", false, "hard"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := model.ParamAllowed(dep, c.b, "strength", c.value); got != c.allow {
				t.Fatalf("ParamAllowed(%q) = %v, want %v", c.value, got, c.allow)
			}
			if got := model.ResolveParams(dep, c.b, map[string]string{"strength": c.value}).Strength; got != c.result {
				t.Fatalf("strength = %q, want %q", got, c.result)
			}
		})
	}
	if got := model.ResolveParams(dep, free, nil).Strength; got != "hard" {
		t.Fatalf("a link that states nothing has strength %q, want the default of the meaning (hard)", got)
	}
}
