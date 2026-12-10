package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// [REQ-517] The guide to connecting agents says that the data goes through the harness to the model provider, how long a token lives
// and how it is replaced and kept, and what the write tools of the same harness risk.
func TestConnectAgentsGuideSaysWhereTheDataGoesAndWhatATokenNeeds(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "docs", "guides", "connect-agents.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"모델 제공자", // the data goes through the harness to the model provider
		"90일",    // the life of a token
		"교체",     // replacing it
		"환경 변수",  // keeping it
		"쓰기 툴",   // the risk of a write tool in the same harness
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the guide does not say %q", want)
		}
	}
}
