package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/contract"
)

// outsideREST is the work that stays outside REST, as the table of ADR-0254 decision 8 has it, with the commands that do each.
var outsideREST = map[string][]string{
	"making the first administrator":          {"admin bootstrap"},
	"getting a token back":                    {"admin issue-token"},
	"the settings a server is started with":   {"api serve", "local"},
	"the protection of the database":          {"api harden"},
	"making the file of a key that is secret": {"secret keygen"},
}

// restWays are the commands that open the files or the database themselves, with the route that does the same work over REST.
var restWays = map[string]string{
	"definitions history":   "GET /v1/definition-sets",
	"definitions revert":    "POST /v1/definition-sets/{set_no}/restores",
	"definitions status":    "GET /v1/definitions-status",
	"falkordb check":        "POST /v1/graph-stores/{store_id}:test",
	"ingest import":         "POST /v1/source-definitions",
	"ingest rekey":          "POST /v1/kgs/{kg}/rekeys",
	"ingest run":            "POST /v1/sync-runs",
	"kg export falkordb":    "POST /v1/kgs/{kg}/graph-store:rebuild",
	"model apply":           "POST /v1/type-overlays",
	"model check":           "POST /v1/type-overlays:validate",
	"model export":          "GET /v1/definition-items/{item_id}",
	"model history":         "GET /v1/definition-items/{item_id}/revisions",
	"model show":            "GET /v1/type-overlays",
	"secret delete":         "DELETE /v1/secrets/{secret_id}",
	"secret list":           "GET /v1/secrets",
	"secret put":            "POST /v1/secrets",
	"secret retire":         "POST /v1/secrets/{secret_id}/versions/{version}:retire",
	"secret rotate":         "POST /v1/secrets/{secret_id}/versions",
	"secret set-hosts":      "PATCH /v1/secrets/{secret_id}",
	"secret set-scope":      "PATCH /v1/secrets/{secret_id}",
	"secret show":           "GET /v1/secrets/{secret_id}",
	"secret webhook-delete": "DELETE /v1/sources/{source_id}/webhook-keys/{webhook_id}",
	"secret webhook-issue":  "POST /v1/sources/{source_id}/webhook-keys",
	"secret webhook-retire": "POST /v1/sources/{source_id}/webhook-keys/{webhook_id}/versions/{version}:retire",
	"secret webhook-rotate": "POST /v1/sources/{source_id}/webhook-keys/{webhook_id}:rotate",
}

// notTheServer are the tools of development and measurement and the helpers that only read or write files of the one who runs them:
// no work of a server (ADR-0256 decision 7).
var notTheServer = []string{"api routes", "bench ingest", "contract", "dev load-truth", "ingest init", "ingest inspect", "sample-source",
	"version", "worldgen"}

// commandGroups are the words that only lead to the commands under them.
var commandGroups = []string{"api", "bench", "definitions", "dev", "falkordb", "ingest", "model", "secret"}

// [REQ-1905] [REQ-1929]
// Five things stay outside REST and no more. Every command the program has is one of them, or has a route in the contract that does
// the same, or is no work of a server; a new command that is none of these fails here. The commands that ask a server (kg, types,
// query, object, catalog, health, whoami, admin user, account and token) are REST already and are not in the table of the help.
func TestOnlyFiveThingsAreDoneOutsideREST(t *testing.T) {
	if len(outsideREST) != 5 {
		t.Errorf("%d things stay outside REST, want the five of ADR-0254 decision 8", len(outsideREST))
	}
	placed := map[string]int{}
	for _, commands := range outsideREST {
		for _, c := range commands {
			placed[c]++
		}
	}
	for c := range restWays {
		placed[c]++
	}
	for _, c := range append(slices.Clone(notTheServer), commandGroups...) {
		placed[c]++
	}
	helps := commandHelps()
	for command := range helps {
		if placed[command] != 1 {
			t.Errorf("the command %q is placed %d times: say how it is done over REST, or a decision says it stays outside", command, placed[command])
		}
	}
	for command := range placed {
		if _, ok := helps[command]; !ok {
			t.Errorf("the table names %q, which the program does not have", command)
		}
	}
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(contract.OpenAPI(), &doc); err != nil {
		t.Fatal(err)
	}
	for command, route := range restWays {
		method, path, _ := strings.Cut(route, " ")
		if _, ok := doc.Paths[path][strings.ToLower(method)]; !ok {
			t.Errorf("%s: the contract has no route %s", command, route)
		}
	}
}
