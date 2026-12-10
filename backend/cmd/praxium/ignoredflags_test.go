package main

import (
	"strings"
	"testing"
)

// [REQ-1199] A flag the start does not use is said once in the log, and a start that uses every flag it was given says nothing.
func TestIgnoredFlagsAreSaidAndUsedOnesAreNot(t *testing.T) {
	o, err := parseServe([]string{"-store", "memory", "-auto-merge", "-definitions-poll", "5s", "-store-read-conns", "3"})
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(ignoredFlags(o), "\n")
	for _, want := range []string{"-auto-merge is ignored", "-definitions-poll is ignored", "-store-read-conns is ignored"} {
		if !strings.Contains(notes, want) {
			t.Errorf("no note %q in %q", want, notes)
		}
	}
	o, err = parseServe([]string{"-store", "postgres", "-store-data-dir", "/d", "-auto-merge", "-definitions-poll", "5s", "-store-read-conns", "3"})
	if err != nil {
		t.Fatal(err)
	}
	if got := ignoredFlags(o); len(got) != 0 {
		t.Errorf("notes for flags that are used: %v", got)
	}
	o, _ = parseServe([]string{"-store", "memory"})
	if got := ignoredFlags(o); len(got) != 0 {
		t.Errorf("notes for flags not given: %v", got)
	}
}
