package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// The five types that a set of parents identifies (ADR-0262, the known limit of the sets), each with the feed of a mapping that tries to write it. The names are made up.
var skpTypes = []string{"MlagDomain", "Tunnel", "OverlaySegment", "OnCallSchedule", "Contract"}

const skpCode = "mapping.identity.set_key_unsupported"

func skpMapping(objectType string) string {
	feed := `{"id":"f1","dataset":"ds_a","object_type":"` + objectType + `","creates_objects":true,"basis":"declared","attributes":[{"attribute":"name","column":"asset_id"}],
	 "identity":[{"components":[{"property":"name","column":"asset_id"}]}]}`
	return impMapping("src_a", feed)
}

// [REQ-1983]
// A mapping for a type that only a set of parents identifies is refused by every way the server takes a definition, each time with the code of the reason: the routes that
// save one (POST and PUT), the check, the proposal that holds several, the offline import into a folder, and the online import, which opens a proposal on a branch: that
// proposal is checked when it is put in review, and the command says the failed check with its code, exits with a failure and leaves no proposal open.
func TestSkpEveryPathThatTakesAMappingRefusesATypeIdentifiedByASetWithItsCode(t *testing.T) {
	for _, typ := range skpTypes {
		t.Run(typ, func(t *testing.T) {
			s := sdfNew(t, true, sdfAll...)
			if st, out, _ := s.call("POST", "/v1/source-definitions", impSource("src_a", "ds_a")); st != 201 {
				t.Fatalf("the source: %d %v", st, out)
			}
			mapping := skpMapping(typ)
			has := func(path string, st int, out any) {
				t.Helper()
				if st < 400 && !strings.Contains(path, ":validate") {
					t.Errorf("%s answers %d, want a refusal of the caller", path, st)
				}
				if !strings.Contains(anyText(out), skpCode) {
					t.Errorf("%s does not name %s: %v", path, skpCode, out)
				}
			}
			st, out, _ := s.call("POST", "/v1/mapping-definitions", mapping)
			has("POST /v1/mapping-definitions", st, out)
			st, out, _ = s.call("POST", "/v1/mapping-definitions:validate", mapping)
			has("POST /v1/mapping-definitions:validate", st, out)
			st, out, _ = s.call("POST", "/v1/proposals", sdfItems(sdfItem("mapping", "src_a", mapping)))
			has("POST /v1/proposals", st, out)

			// the offline import writes nothing of it
			d := modelWiring(t)
			dir := t.TempDir()
			code, o, e := impImport(t, d, dir, impSource("src_a", "ds_a"), mapping)
			if code == exitOK || !strings.Contains(o+e, skpCode) {
				t.Errorf("the offline import: %d %s%s", code, o, e)
			}

			// the online import: a failure with the code, and no proposal left open
			hs := httptest.NewServer(s.handler)
			defer hs.Close()
			sp, mp := impFiles(t, impSource("src_a", "ds_a"), mapping)
			code, o, e = impRun(t, d, "-endpoint", hs.URL, "-token", fakeToken, "-source", sp, "-mapping", mp)
			if code == exitOK || !strings.Contains(o+e, skpCode) || !strings.Contains(o+e, "is closed") {
				t.Errorf("the online import: %d\n%s%s", code, o, e)
			}
			if strings.Contains(o, "is in review") {
				t.Errorf("the online import said that the proposal is in review: %s", o)
			}
			st, out, _ = s.call("GET", "/v1/proposals?limit=100", "")
			for _, row := range out["data"].([]any) {
				if state := row.(map[string]any)["state"]; state == "in_review" || state == "approved" || state == "draft" {
					t.Errorf("a proposal is left %v: %v", state, row)
				}
			}

			// a mapping that is saved, then changed to one of the type: the change is refused and the saved one stays
			if st, out, _ = s.call("POST", "/v1/mapping-definitions", impMapping("src_a", impFeed("f1", "ds_a"))); st != 201 {
				t.Fatalf("the mapping of a server: %d %v", st, out)
			}
			st, out, _ = s.call("PUT", "/v1/mapping-definitions/src_a", mapping, "If-Match", `"r1"`)
			has("PUT /v1/mapping-definitions/src_a", st, out)
			if st, out, _ = s.call("GET", "/v1/mapping-definitions/src_a", ""); st != 200 || !strings.Contains(anyText(out), "PhysicalServer") || strings.Contains(anyText(out), typ) {
				t.Errorf("the saved mapping after the refused change: %d %v", st, out)
			}
		})
	}
}

// anyText is the JSON text of an answer, to look for a code in it.
func anyText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
