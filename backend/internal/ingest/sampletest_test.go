package ingest

import (
	"encoding/json"
	"strings"
	"testing"
)

func smpCount(n int) *int { return &n }

func smpPreview() SamplePreview {
	return SamplePreview{
		Datasets: []SampleDataset{{Dataset: "d", Feeds: []SampleFeed{{Feed: "f", ObjectType: "Server", Distinct: 2}, {Feed: "g", ObjectType: "Rack", Distinct: 1}}}},
		Links:    []SampleLink{{Link: "l", LinkType: "in_rack", Matched: 2}},
		Problems: []SampleProblem{{Kind: "missing_identity"}},
	}
}

// [REQ-171] A sample test is judged by the counts the preview of the rows gives: contains looks only at what it lists, exact at everything.
func TestSampleTestsAreJudgedAgainstThePreview(t *testing.T) {
	two := SampleTest{Expect: SampleExpect{Objects: []ExpectObjects{{ObjectType: "Server", Count: smpCount(2)}}, Links: []ExpectLinks{{LinkType: "in_rack", Matched: 2}}, Problems: []string{"missing_identity"}}}
	if f := judgeSample(two, smpPreview()); len(f) != 0 {
		t.Fatalf("it holds: %v", f)
	}
	two.Mode = SampleModeExact
	if f := judgeSample(two, smpPreview()); len(f) != 1 || !strings.Contains(f[0], "Rack") {
		t.Fatalf("exact finds the object type that is not listed: %v", f)
	}
	merged := SampleTest{Expect: SampleExpect{Objects: []ExpectObjects{{ObjectType: "Server", Count: smpCount(3)}, {ObjectType: "Switch", Min: smpCount(1)}},
		Absent: []ExpectAbsent{{ObjectType: "Rack"}, {Problem: "missing_identity"}, {LinkType: "in_rack"}}}}
	if f := judgeSample(merged, smpPreview()); len(f) != 5 {
		t.Fatalf("each broken expectation is told: %v", f)
	}
}

// [REQ-171] A test gives rows for datasets of the source, and the tests of a mapping are run in the order of their names; a dataset the source does not have fails the test.
func TestRunSampleTestsRunsEachTestOfTheMapping(t *testing.T) {
	src := Source{ID: "s", Adapter: "file", Datasets: []Dataset{{ID: "d", Parser: "csv", NaturalKey: []string{"a"}, Columns: []Column{{Name: "a"}}}}}
	p := &Plan{Source: src, Mapping: Mapping{Tests: map[string]SampleTest{
		"b_bad_dataset": {Input: map[string][]json.RawMessage{"nope": {json.RawMessage(`{"a":"1"}`)}}},
		"a_bad_mode":    {Mode: "all"},
	}}}
	got := RunSampleTests(p, 0)
	if len(got) != 2 || got[0].Name != "a_bad_mode" || got[1].Name != "b_bad_dataset" || got[0].Passed || got[1].Passed || len(got[1].Failures) != 1 {
		t.Fatalf("got %+v", got)
	}
}
