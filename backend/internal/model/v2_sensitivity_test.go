package model_test

import (
	"slices"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// newProps are the properties of a type that the second version added, by name; a type of the first version fails the test.
func newProps(t *testing.T, reg *model.Registry, typeName string) map[string]model.Property {
	t.Helper()
	log, err := model.StandardChangelog()
	if err != nil {
		t.Fatal(err)
	}
	ot, ok := reg.ObjectTypeByName(typeName)
	if !ok || !slices.Contains(log.Versions[1].Added, ot.ID.String()) {
		t.Fatalf("%s is not a type the second version added", typeName)
	}
	out := map[string]model.Property{}
	for _, p := range reg.EffectiveProperties(ot.ID) {
		out[p.Name] = p
	}
	return out
}

func wantGrade(t *testing.T, reg *model.Registry, typeName, prop string, want model.Sensitivity) {
	t.Helper()
	p, ok := newProps(t, reg, typeName)[prop]
	if !ok {
		t.Errorf("%s has no property %s", typeName, prop)
	} else if got := p.EffectiveSensitivity(); got != want {
		t.Errorf("%s.%s is %s, want %s", typeName, prop, got, want)
	}
}

// [REQ-1560]
// A value tied to a person is restricted, money and the detail of what an agent may do are confidential, the name of a new type is
// open, and the properties a row scope key would be made of are there.
func TestV2PersonalAndMoneyValuesOfTheNewTypesAreNotOpen(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"DemandRequest", "requester_ref"}, {"Job", "requested_job_name"}, {"UsageSummary", "amount_used"}} {
		wantGrade(t, reg, c[0], c[1], model.SensitivityRestricted)
	}
	for _, c := range [][2]string{{"InvestmentCase", "amount"}, {"InvestmentCase", "currency"}, {"AgentScope", "scope_detail"}} {
		wantGrade(t, reg, c[0], c[1], model.SensitivityConfidential)
	}
	for _, typeName := range []string{"Job", "Allocation", "UsageSummary", "DemandRequest"} {
		for _, prop := range []string{"project_code", "service_name", "owner_team"} {
			if _, ok := newProps(t, reg, typeName)[prop]; !ok {
				t.Errorf("%s has no property %s", typeName, prop)
			}
		}
	}
	log, err := model.StandardChangelog()
	if err != nil {
		t.Fatal(err)
	}
	named := 0
	for _, ot := range reg.ObjectTypes() {
		if !slices.Contains(log.Versions[1].Added, ot.ID.String()) {
			continue
		}
		for _, p := range reg.EffectiveProperties(ot.ID) {
			if p.Name != "name" {
				continue
			}
			named++
			if got := p.EffectiveSensitivity(); got != model.SensitivityOpen {
				t.Errorf("%s.name is %s, want open", ot.Name, got)
			}
		}
	}
	if named == 0 {
		t.Error("no new type has a name property")
	}
}

// [REQ-1562]
// What a rule, an address object and a service object hold is confidential, the number of a rule is open, the hit count keeps the
// present value only, and the properties a row scope key would be made of are there.
func TestV2SecurityContentIsConfidentialAndTheHitCountIsDynamic(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	for typeName, props := range map[string][]string{
		"SecurityRule":  {"action", "direction", "protocol", "source_ports", "destination_ports", "hit_count"},
		"NatRule":       {"nat_kind", "translated_address", "translated_ports", "hit_count"},
		"AddressObject": {"address_kind", "value"},
		"ServiceObject": {"protocol", "source_ports", "destination_ports"},
	} {
		for _, prop := range props {
			wantGrade(t, reg, typeName, prop, model.SensitivityConfidential)
		}
	}
	for _, typeName := range []string{"SecurityRule", "NatRule"} {
		wantGrade(t, reg, typeName, "rule_id", model.SensitivityOpen)
		wantGrade(t, reg, typeName, "position", model.SensitivityOpen)
		if got := newProps(t, reg, typeName)["hit_count"].ChangeClass; got != model.ChangeDynamic {
			t.Errorf("%s.hit_count is %s, want dynamic", typeName, got)
		}
	}
	for _, typeName := range []string{"SecurityRule", "NatRule", "AddressObject", "AddressGroup", "ServiceObject", "ServiceGroup"} {
		for _, prop := range []string{"owner_team", "service_name"} {
			if _, ok := newProps(t, reg, typeName)[prop]; !ok {
				t.Errorf("%s has no property %s", typeName, prop)
			}
		}
	}
}

// [REQ-1555]
// A version of an AI model is an artifact pointed at by the hash of its content, and the endpoint of a model is a kind of endpoint.
func TestV2AModelVersionIsAVersionedArtifactAndItsEndpointAnEndpoint(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	ver, _ := reg.ObjectTypeByName("AiModelVersion")
	if !slices.ContainsFunc(ver.Traits, func(id model.TraitID) bool { return id.String() == "tr.versioned_artifact" }) {
		t.Errorf("AiModelVersion has the traits %v, want tr.versioned_artifact", ver.Traits)
	}
	if _, ok := newProps(t, reg, "AiModelVersion")["content_digest"]; !ok {
		t.Error("AiModelVersion has no content_digest")
	}
	ep, _ := reg.ObjectTypeByName("ModelEndpoint")
	base, _ := reg.ObjectTypeByName("Endpoint")
	if ep.Parent.String() != base.ID.String() {
		t.Errorf("the parent of ModelEndpoint is %s, want %s", ep.Parent, base.ID)
	}
}
