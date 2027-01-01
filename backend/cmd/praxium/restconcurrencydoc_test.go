package main

import (
	"os"
	"strings"
	"testing"
)

// [REQ-1511]
// The four values that keep one change from writing over another are explained in one table of section 3-6 of rest-api.md.
func TestTheFourConcurrencyValuesAreInOneTableOfTheRESTDocument(t *testing.T) {
	data, err := os.ReadFile("../../../docs/design-docs/rest-api.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(data), "\n### 3-6.")
	if !found {
		t.Fatal("rest-api.md has no section 3-6")
	}
	section, _, _ = strings.Cut(section, "\n### ")
	var tables [][]string
	inTable := false
	for _, line := range strings.Split(section, "\n") {
		row := strings.HasPrefix(line, "|")
		if row && !inTable {
			tables = append(tables, nil)
		}
		if inTable = row; row {
			first, _, _ := strings.Cut(strings.TrimPrefix(line, "|"), "|")
			tables[len(tables)-1] = append(tables[len(tables)-1], strings.TrimSpace(first))
		}
	}
	if len(tables) != 1 || len(tables[0]) != 6 {
		t.Fatalf("section 3-6 has the tables %v, want one with a header and four values", tables)
	}
	for i, name := range []string{"`If-Match`", "`if_match`", "`expect_version`", "`content_hash`"} {
		if got := tables[0][i+2]; !strings.Contains(got, name) {
			t.Errorf("row %d of the table is %q, want %s", i+1, got, name)
		}
	}
}
