package main

import (
	"fmt"
	"net/http"
	"testing"
)

// The views that the documents name read empty on a fresh KG that has the standard model, over the route of a real server (ADR-0261). The KG is made by the
// route, nothing is read into it. Every helper starts with mvw.

// [REQ-1975]
// Each view the documents name is a free-form query that the server answers with 200 and no row: the common views, the views of the checks the standard model
// has (redundancy_status, allotment_status) and the view of a type and of a link type.
func TestMvwEveryDocumentedViewReadsEmptyOverTheRouteOnAFreshKG(t *testing.T) {
	s2, _ := rstServeTuned(t, "-solo-approval", nil, "-queries", "-queries-harden")
	defer func() {
		if t.Failed() {
			t.Log(s2.errs())
		}
	}()
	rstOK(t, "make the KG", rstDo(t, s2, http.MethodPost, "/v1/kgs", "mvw-kg-make", `{"name":"main","role":"production"}`), http.StatusCreated)
	views := []string{"object", "link", "attribute", "identifier", "redundancy_status", "identity_event", "allotment_status", "value_change",
		"physical_server", "rack", "mounted_in", "capacity_allotment", "usage_summary"}
	for i, v := range views {
		a := rstDo(t, s2, http.MethodPost, "/v1/kgs/main/queries:run", fmt.Sprintf("mvw-run-%03d", i), fmt.Sprintf(`{"sql":"SELECT * FROM %s"}`, v))
		if a.status != http.StatusOK {
			t.Errorf("%s: %d %s", v, a.status, a.text)
			continue
		}
		if rows, ok := irwAt(a.doc, "data").([]any); !ok || len(rows) != 0 {
			t.Errorf("%s: the rows are %v", v, irwAt(a.doc, "data"))
		}
	}
}
