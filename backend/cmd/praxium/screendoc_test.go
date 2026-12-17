package main

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// The page of query execution and the screen of the queries (ADR-0252). The operating system may be known here and not in the package of the screen.

// the names that stand between two backticks in the part of the page of query execution that lists what a query may use
var screenDocNames = regexp.MustCompile("`([a-z0-9_]+)`")

func screenListedOnThePage(t *testing.T, section string) []string {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/design-docs/query-execution.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	start := strings.Index(text, "<!-- allowed:"+section+" -->")
	end := strings.Index(text, "<!-- /allowed:"+section+" -->")
	if start < 0 || end < start {
		t.Fatalf("the page has no list of %s between its markers", section)
	}
	seen := map[string]bool{}
	var names []string
	for _, m := range screenDocNames.FindAllStringSubmatch(text[start:end], -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			names = append(names, m[1])
		}
	}
	sort.Strings(names)
	return names
}

// [REQ-1849]
// The page of query execution lists what a query may call and cast to, and the list is the one the screen reads.
func TestScreenThePageListsWhatTheCodeAllows(t *testing.T) {
	for _, c := range []struct {
		section string
		code    []string
	}{{"functions", queryexec.AllowedFunctions()}, {"types", queryexec.AllowedTypes()}} {
		page := screenListedOnThePage(t, c.section)
		code := map[string]bool{}
		for _, n := range c.code {
			code[n] = true
		}
		for _, n := range page {
			if !code[n] {
				t.Errorf("the page lists %s among the %s, and the screen does not allow it", n, c.section)
			}
			delete(code, n)
		}
		for n := range code {
			t.Errorf("the screen allows %s among the %s, and the page does not list it", n, c.section)
		}
	}
}
