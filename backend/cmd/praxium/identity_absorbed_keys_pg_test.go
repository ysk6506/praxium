package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// [REQ-2071]
// A merge keeps the keys of the absorbed object as its records give them, in the normal form of the values, also when the mapping does not make the properties of a key
// attributes of the object.
func TestIdentityAbsorbedKeysAreTheOnesTheRecordsGive(t *testing.T) {
	s := splStart(t, func(b *splAPI) (string, string) {
		feed := `{"id":"f_src_b","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"declared",
		  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"primary_address","column":"ip"}],
		  "identity":[{"components":[{"property":"system_uuid","column":"uuid"}],"priority":1}` + upbSerialKey + `]}`
		return fmt.Sprintf(upbSourceB, "http://"+b.hostPort()+"/v1"), impMapping("src_b", feed)
	})
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", upbServerB("b-1", "UUID-1", "192.0.2.10", ""))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	// the record of src_b gives the serial number of the server of src_a: the two are one, and the object of the uuid alone is absorbed
	s.b.set("/servers", upbServerB("b-1", "UUID-1", "192.0.2.10", "SN-1"))
	s.splRun(t, "src_b")
	a := s.splCall(t, http.MethodGet, "/v1/kgs/main/identity-events?filter[kind][equals]=merge", "", "")
	list, _ := irwAt(a.doc, "data").([]any)
	if a.status != http.StatusOK || len(list) != 1 {
		t.Fatalf("one merge: %d %s", a.status, a.text)
	}
	keys := fmt.Sprint(irwAt(list[0], "absorbed_keys"))
	if !strings.Contains(keys, "map[scheme:pr.physical_server.system_uuid value:UUID-1]") {
		t.Errorf("the keys of the absorbed server: %s, in %s", keys, a.text)
	}
}
