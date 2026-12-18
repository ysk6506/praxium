package main

import (
	"net/http"
	"strings"
	"testing"
)

// [REQ-1983]
// A mapping for a type that only a set of parents identifies is refused by a server that runs sources, with the code and the reason in the answer, on the route that saves
// a mapping and on the trial of a source with the mapping as a candidate; no run of it can start, so the server never makes such an object under a key that is not its
// own (ADR-0262, the known limit of the sets). The other paths (the check, the proposal, the two imports) are in setkey_paths_test.go.
func TestSkrAMappingForATypeIdentifiedByASetIsRefusedByName(t *testing.T) {
	s, _ := rstServeTuned(t, "-solo-approval", nil, "-queries", "-queries-harden")
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "skr-kg-key-1", `{"name":"main","role":"production"}`), http.StatusCreated)
	rstOK(t, "source", rstDo(t, s, http.MethodPost, "/v1/source-definitions", "skr-src-key-1", `{"version":1,"id":"src_t","adapter":"file","connection":{"files":{"ds_t":"t.csv"}},
	 "datasets":[{"id":"ds_t","parser":"csv","natural_key":["name"],"columns":[{"name":"name"}]}]}`), http.StatusCreated)
	for _, typ := range skpTypes {
		mapping := `{"version":1,"id":"src_t","feeds":[{"id":"f_t","dataset":"ds_t","object_type":"` + typ + `","creates_objects":true,
		 "basis":"declared","attributes":[{"attribute":"name","column":"name"}],"identity":[{"components":[{"property":"name","column":"name"}]}]}]}`
		a := rstDo(t, s, http.MethodPost, "/v1/mapping-definitions", "skr-map-key-"+typ, mapping)
		if a.status < 400 || a.status >= 500 {
			t.Fatalf("%s: the mapping of a type identified by a set is answered with %d %s, want a refusal of the caller", typ, a.status, a.text)
		}
		if !strings.Contains(a.text, skpCode) {
			t.Errorf("%s: the refusal does not name the reason: %s", typ, a.text)
		}
		item := `{"kind":"mapping","name":"src_t","body":` + mapping + `}`
		trial := rstDo(t, s, http.MethodPost, "/v1/trial-ingests", "skr-trial-key-"+typ, `{"kg":"main","source_id":"src_t","candidate":{"items":[`+item+`]}}`)
		if trial.status < 400 || trial.status >= 500 || !strings.Contains(trial.text, skpCode) {
			t.Errorf("%s: the trial with the candidate is answered with %d %s, want a refusal of the caller that names %s", typ, trial.status, trial.text, skpCode)
		}
	}
}
