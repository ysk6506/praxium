package main

import (
	"net/http"
	"strings"
	"testing"
)

// The decision of a person about two objects does not make the next runs stop for definitions_changed (ADR-0242 decision 3, ADR-0264): the decisions are not part of the
// definition set of a source, so a merge or a split changes what the KG holds and not what the definitions say. What does make a source stop once is that a second source that
// uses the same types was collected for the first time (the definition set of the first source takes in the definitions of the sources that share its types, ADR-0235 decision 4).
// Every helper starts with ddg. The data is made up.

// ddgRun starts a run that accepts nothing and says how it ended: its stage and the codes of the safeguards that raised.
func (s *splServer) ddgRun(t *testing.T, source string) (stage string, guard string) {
	t.Helper()
	a := s.splCall(t, http.MethodPost, "/v1/sync-runs", splKeyOf("run"), `{"kg":"main","source_id":"`+source+`"}`)
	done := s.splAwait(t, irwRunID(t, a))
	var codes []string
	list, _ := irwAt(done.doc, "data", "guard").([]any)
	for _, g := range list {
		if m, ok := g.(map[string]any); ok {
			codes = append(codes, m["code"].(string))
		}
	}
	stage, _ = irwAt(done.doc, "data", "stage").(string)
	return stage, strings.Join(codes, ",")
}

// [REQ-1992]
func TestDdgADecisionAboutTwoObjectsDoesNotStopTheNextRunsAsAChangeOfDefinitionsDoes(t *testing.T) {
	s := splUp(t, false)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h1.example.test"))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	// the second source was collected for the first time: the first one takes in its definitions, and stops once
	if stage, guard := s.ddgRun(t, "src_a"); stage != "canceled" || guard != "definitions_changed" {
		t.Fatalf("the first source after the second joined: %s %q, wanted it stopped once for definitions_changed", stage, guard)
	}
	s.splRun(t, "src_a")
	for _, source := range []string{"src_a", "src_b"} {
		if stage, guard := s.ddgRun(t, source); stage != "succeeded" || guard != "" {
			t.Fatalf("%s with nothing changed: %s %q", source, stage, guard)
		}
	}
	// a person decides that the two servers are one, and later that they are two
	ids := s.splServers(t)
	candidate := s.splCandidate(t, ids["a-1"], ids["b-1"])
	s.splDecide(t, candidate, "same", ids["a-1"])
	s.splApplied(t, "merge", 1)
	for _, source := range []string{"src_a", "src_b"} {
		if stage, guard := s.ddgRun(t, source); stage != "succeeded" || guard != "" {
			t.Errorf("%s after the merge: %s %q, wanted a run that is not stopped", source, stage, guard)
		}
	}
	s.splRevert(t, ids["b-1"])
	s.splApplied(t, "split", 1)
	for _, source := range []string{"src_a", "src_b"} {
		if stage, guard := s.ddgRun(t, source); stage != "succeeded" || guard != "" {
			t.Errorf("%s after the split: %s %q, wanted a run that is not stopped", source, stage, guard)
		}
	}
}
