package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/contract"
)

// [REQ-1827]
// The guide that `ingest init` writes tells how to take the id out of a link for the next request and that a POST among the steps needs post_reads, and the
// schema of the definition body in the contract has the transform of the values of a step and of a parent block, so a screen or a program that reads
// the contract knows the field.
func TestHcpTheGuideAndTheContractSpeakOfTheTransformOfTheValuesAStepTakes(t *testing.T) {
	out := filepath.Join(t.TempDir(), "ex")
	if code, _, stderr := cmdRun(t, "ingest", "init", "-out", out); code != exitOK {
		t.Fatalf("init failed (%d): %s", code, stderr)
	}
	raw, err := os.ReadFile(filepath.Join(out, "ingest-definitions.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"from.transform", "last_segment", "post_reads", "ADR-0251", "values_not_sent", "report.datasets[].not_sent"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the guide does not mention %q", want)
		}
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(contract.OpenAPI(), &doc); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"DefFrom", "DefParent"} {
		if _, ok := doc.Components.Schemas[name].Properties["transform"]; !ok {
			t.Errorf("the schema %s of the contract has no transform", name)
		}
	}
}
