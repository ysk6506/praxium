package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// [REQ-1823]
// Example 4 of ADR-0239 is the source that the reading test of internal/httpsource reads end to end: the two texts are the same but for the address and the
// absent secret, so the example cannot drift from what the program does.
func TestHcpExampleFourOfAdr0239IsTheSourceTheReadingTestReads(t *testing.T) {
	root := repoRoot(t)
	files, err := filepath.Glob(filepath.Join(root, "docs", "design-docs", "adr", "0239-*.md"))
	if err != nil || len(files) != 1 {
		t.Fatalf("the ADR: %v %v", files, err)
	}
	adr, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(adr), "**예 4.")
	if !ok {
		t.Fatal("no example 4 in the ADR")
	}
	block := regexp.MustCompile("(?s)```json\n(.*?)\n```").FindStringSubmatch(after)
	if block == nil {
		t.Fatal("no source in example 4")
	}
	example := strings.Replace(block[1], "https://bmc01.example.test/redfish/v1", "https://api.example.test/v1", 1)
	example = strings.Replace(example, `"follow_scope": "origin",`, `"follow_scope": "origin", "auth": {"kind": "none"},`, 1)
	src, err := os.ReadFile(filepath.Join(root, "backend", "internal", "httpsource", "hcp_adr_example_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	held := regexp.MustCompile("(?s)const hcpExample4Src = `(.*?)`").FindSubmatch(src)
	if held == nil {
		t.Fatal("the reading test has no source")
	}
	var a, b any
	if err := json.Unmarshal([]byte(example), &a); err != nil {
		t.Fatalf("the example of the ADR: %v", err)
	}
	if err := json.Unmarshal(held[1], &b); err != nil {
		t.Fatalf("the source of the reading test: %v", err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("example 4 of ADR-0239 is not the source the reading test reads:\n adr  %s\n test %s", example, held[1])
	}
}
