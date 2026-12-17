package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// The ids of runs and trials, and the two ways to name a KG (ADR-0253 decisions 4 and the prefixed ids). Every name here starts with rcs.

// [REQ-1866] A run and a trial are named by a prefixed string, as a proposal is: the answer, its address and every reference to it say R-000008 and
// T-000001; a bare number is not an id, and the prefix is the only way in.
func TestRcsRunsAndTrialsAreNamedByPrefixedStrings(t *testing.T) {
	fake := irNewFake()
	fake.sources = irSources()
	fake.irPut(irRun(7, "src_inventory", "succeeded"))
	e := irServer(t, fake, access.RoleOperator)
	r := e.irPost("/v1/sync-runs", irStartBody, "key-rcs-0001")
	if r.status != http.StatusAccepted || irData(t, r)["id"] != "R-000008" || r.header.Get("Location") != "/v1/sync-runs/R-000008" {
		t.Fatalf("a start: %d %v %s", r.status, r.header, r.body)
	}
	if got := e.get("/v1/sync-runs/R-000008"); got.status != http.StatusOK || irData(t, got)["id"] != "R-000008" {
		t.Errorf("the run by its id: %d %s", got.status, got.body)
	}
	for _, bare := range []string{"/v1/sync-runs/8", "/v1/sync-runs/r-000008", "/v1/sync-runs/T-000008", "/v1/sync-runs/R-", "/v1/sync-runs/R-x"} {
		if got := e.get(bare); got.status != http.StatusNotFound || got.code(t) != "not_found.resource" {
			t.Errorf("%s: %d %s, want 404 not_found.resource", bare, got.status, got.body)
		}
	}
	// a client of an earlier release sends the number: the answer names the form that is the id now
	if got := e.get("/v1/sync-runs/8"); !strings.Contains(got.json(t)["fix"].(string), "R-000007") {
		t.Errorf("the fix of a bare run number names the form of the id: %s", got.body)
	}
	list := e.get("/v1/sync-runs")
	for _, row := range list.json(t)["data"].([]any) {
		if id, _ := row.(map[string]any)["id"].(string); len(id) < 3 || id[:2] != "R-" {
			t.Errorf("a run in the list has the id %v", row.(map[string]any)["id"])
		}
	}

	trials := trNewFake()
	te := trServer(t, trials, access.RoleEditor)
	started := te.trSend("POST", "/v1/trial-ingests", trStart)
	if started.status != http.StatusAccepted || irData(t, started)["id"] != "T-000001" {
		t.Fatalf("a trial start: %d %s", started.status, started.body)
	}
	if got := te.trSend("GET", "/v1/trial-ingests/T-000001", ""); got.status != http.StatusOK {
		t.Errorf("the trial by its id: %d %s", got.status, got.body)
	}
	for _, bare := range []string{"/v1/trial-ingests/1", "/v1/trial-ingests/R-000001"} {
		if got := te.trSend("GET", bare, ""); got.status != http.StatusNotFound || !strings.Contains(got.json(t)["fix"].(string), "T-000003") {
			t.Errorf("%s: %d %s, want 404 with a fix that names the form T-000003", bare, got.status, got.body)
		}
	}
}

// [REQ-1867] A KG is named in the request by its alias or by its id, on every route that has the KG in its path, and the answers name it both ways:
// the id as it is, and the alias in as_of.kg_alias or in the KG's own id and alias fields.
func TestRcsEveryKGRouteTakesTheAliasAndTheIDAndAnswersWithBoth(t *testing.T) {
	w := newKGHarness(t)
	one := w.get("/v1/kgs/main").json(t)["data"].(map[string]any)
	id, alias := one["id"].(string), one["alias"].(string)
	if id == "" || alias != "main" || id == alias {
		t.Fatalf("the KG tells its id and its alias: %v", one)
	}
	rack := sampleRackID
	for _, tail := range []string{"", "/objects/" + rack, "/objects/" + rack + "/links", "/graph-versions", "/schema", "/health", "/flapping-states"} {
		byAlias, byID := w.get("/v1/kgs/"+alias+tail), w.get("/v1/kgs/"+id+tail)
		if byAlias.status != byID.status {
			t.Errorf("%s: the alias answers %d and the id %d", tail, byAlias.status, byID.status)
			continue
		}
		if byAlias.status != http.StatusOK {
			continue
		}
		meta, _ := byID.json(t)["meta"].(map[string]any)
		asOf, _ := meta["as_of"].(map[string]any)
		if asOf != nil && (asOf["kg"] != id || asOf["kg_alias"] != alias) {
			t.Errorf("%s: as_of names the KG %v and %v, want %s and %s", tail, asOf["kg"], asOf["kg_alias"], id, alias)
		}
	}
	for _, kg := range []string{alias, id} {
		search := w.post("/v1/kgs/"+kg+"/objects:search", `{"object_type":"Rack","limit":1,"shape":"items"}`)
		meta, _ := search.json(t)["meta"].(map[string]any)
		asOf, _ := meta["as_of"].(map[string]any)
		if search.status != http.StatusOK || asOf["kg"] != id || asOf["kg_alias"] != alias {
			t.Errorf("a search by %s: %d %s", kg, search.status, search.body)
		}
	}
	if gone := w.get("/v1/kgs/nothing/schema"); gone.status != http.StatusNotFound {
		t.Errorf("a KG that is not there: %d", gone.status)
	}
}
