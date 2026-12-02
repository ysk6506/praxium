package ingest

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// A key of the model made of properties that also names a scheme (ADR-0138). Every helper starts with sxp.

const sxpSource = `{"id":"src_bmc","adapter":"file","datasets":[
 {"id":"ds_bmc","parser":"csv","natural_key":["id"],"columns":[{"name":"id"},{"name":"mac"},{"name":"n"}]}]}`

// sxpMapping is a feed of BMCs whose key is the one given.
func sxpMapping(key string) string {
	return `{"feeds":[{"id":"f_bmc","dataset":"ds_bmc","object_type":"Bmc","creates_objects":true,"basis":"observed","attributes":[{"attribute":"name","column":"n"}],"identity":[` + key + `]}]}`
}

const sxpKey = `{"scheme":"bmc_mac","components":[{"property":"mac_address","column":"mac"}]}`

// [REQ-735]
func TestCompileScaleReadsAKeyThatNamesASchemeAndItsPropertiesAndKeysTheObjectAsTheLoaderDoes(t *testing.T) {
	plan := sxScalePlan(t, sxpSource, sxpMapping(sxpKey))
	mem, _ := sxReceive(t, plan, sxTexts{"ds_bmc": "id,mac,n\nb1,02:00:5E:00:00:01,bmc one\n"}, PageOptions{MaxRows: 10})
	keys := sxKeysOf(mem.pages, "ds_bmc", 0, 0)
	reg := sxRegistry(t)
	bmc, _ := reg.ObjectTypeByName("Bmc")
	var mac model.Property
	for _, p := range reg.EffectiveProperties(bmc.ID) {
		if p.Name == "mac_address" {
			mac = p
		}
	}
	value, err := model.NormalizeValue(mac.ValueType, "02:00:5E:00:00:01")
	if err != nil {
		t.Fatal(err)
	}
	// the loader forms the key of the properties alone (devload's formKey), and so does the mapping
	want, err := graph.NewObjectID(bmc.ID, []graph.KeyPart{{Kind: graph.PartProperty, Ref: mac.ID.String(), Value: value}})
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0].Cand != want.String() {
		t.Fatalf("the key of the row: %+v, want the id %s", keys, want)
	}
	for _, p := range mem.pages {
		if len(p.Claims) != 0 {
			t.Errorf("the scheme of the key claims an identifier: %+v", p.Claims)
		}
	}
	// the current compile refuses a key that names both, as before
	if _, err := sxCompile(t, sxpSource, sxpMapping(sxpKey), false); err == nil || !strings.Contains(strings.Join(sxErrors(err), " "), "mapping.identity.scheme_or_components") {
		t.Errorf("the current compile reads a key of a scheme and properties: %v", err)
	}
}

// [REQ-735]
func TestCompileScaleRefusesAKeyOfASchemeAndPropertiesThatTheModelDoesNotHave(t *testing.T) {
	cases := []struct{ name, key, want string }{
		{"a scheme the model lacks", `{"scheme":"no_such","components":[{"property":"mac_address","column":"mac"}]}`, "mapping.identity.unknown_scheme /feeds/0/identity/0/scheme"},
		{"another property", `{"scheme":"bmc_mac","components":[{"property":"name","column":"n"}]}`, "mapping.identity.scheme_not_a_key /feeds/0/identity/0/scheme"},
		{"a scheme that is no key of the type", `{"scheme":"wwn","components":[{"property":"mac_address","column":"mac"}]}`, "mapping.identity.scheme_not_a_key /feeds/0/identity/0/scheme"},
		{"a column of its own", `{"scheme":"bmc_mac","column":"mac","components":[{"property":"mac_address","column":"mac"}]}`, "mapping.identity.scheme_or_components /feeds/0/identity/0"},
		{"a column the dataset lacks", `{"scheme":"bmc_mac","components":[{"property":"mac_address","column":"nope"}]}`, "/feeds/0/identity/0/components/0/column"},
		{"a property the type lacks", `{"scheme":"bmc_mac","components":[{"property":"nope","column":"mac"}]}`, "/feeds/0/identity/0/components/0/property"},
	}
	for _, c := range cases {
		_, err := sxCompile(t, sxpSource, sxpMapping(c.key), true)
		if got := strings.Join(sxErrors(err), "\n"); !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
