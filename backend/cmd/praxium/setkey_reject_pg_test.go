package main

import (
	"net/http"
	"strings"
	"testing"
)

// [REQ-1983]
// A mapping for a type that only a set of parents identifies (Tunnel) is refused when it is saved, with the code and the reason in the answer, and no run of it can
// start: the server never makes such an object under a key that is not its own (ADR-0262, the known limit of the sets).
func TestSkrAMappingForATypeIdentifiedByASetIsRefusedByName(t *testing.T) {
	s, _ := rstServeTuned(t, "-solo-approval", nil, "-queries", "-queries-harden")
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "skr-kg-key-1", `{"name":"main","role":"production"}`), http.StatusCreated)
	rstOK(t, "source", rstDo(t, s, http.MethodPost, "/v1/source-definitions", "skr-src-key-1", `{"version":1,"id":"src_t","adapter":"file","connection":{"files":{"ds_t":"t.csv"}},
	 "datasets":[{"id":"ds_t","parser":"csv","natural_key":["name"],"columns":[{"name":"name"}]}]}`), http.StatusCreated)
	a := rstDo(t, s, http.MethodPost, "/v1/mapping-definitions", "skr-map-key-1", `{"version":1,"id":"src_t","feeds":[{"id":"f_t","dataset":"ds_t","object_type":"Tunnel","creates_objects":true,
	 "basis":"declared","attributes":[{"attribute":"name","column":"name"}],"identity":[{"components":[{"property":"name","column":"name"}]}]}]}`)
	if a.status < 400 || a.status >= 500 {
		t.Fatalf("the mapping of a type identified by a set is answered with %d %s, want a refusal of the caller", a.status, a.text)
	}
	if !strings.Contains(a.text, "set_key_unsupported") {
		t.Errorf("the refusal does not name the reason: %s", a.text)
	}
	t.Log(a.status, a.text)
}
