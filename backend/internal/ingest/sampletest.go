package ingest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// The synthetic sample tests of a mapping (REQ-171, definitions.md section 10). A mapping holds tests by name; each gives rows
// for datasets of its source and says what the feeds and links of the mapping must make of them. A test runs the same row-by-row
// work as the preview of a mapping (PreviewSamples), so what a sample means is implemented once. A test holds synthetic rows
// only: no real record is put in a definition (ADR-0003).

// SampleTest is one test of a mapping.
type SampleTest struct {
	// Input is the rows by dataset id, JSON values as an API gives them.
	Input  map[string][]json.RawMessage `json:"input"`
	Expect SampleExpect                 `json:"expect"`
	// Mode is contains (what is expected is there; the default) or exact (and nothing else is).
	Mode string `json:"mode,omitempty"`
}

// The modes of a sample test.
const (
	SampleModeContains = "contains"
	SampleModeExact    = "exact"
)

// SampleExpect is what a test expects of the rows.
type SampleExpect struct {
	// Objects are the objects expected, by object type: how many distinct objects the feeds of the type make of the rows.
	Objects []ExpectObjects `json:"objects,omitempty"`
	// Links are the links expected, by link type: how many link ends found their other end among the rows.
	Links []ExpectLinks `json:"links,omitempty"`
	// Absent are the things that must not come out of the rows.
	Absent []ExpectAbsent `json:"absent,omitempty"`
	// Problems are the kinds of problems the rows must give.
	Problems []string `json:"problems,omitempty"`
}

// ExpectObjects expects Count distinct objects of the type (exactly, or at least Min when Count is left out).
type ExpectObjects struct {
	ObjectType string `json:"object_type"`
	Count      *int   `json:"count,omitempty"`
	Min        *int   `json:"min,omitempty"`
}

// ExpectLinks expects Matched link ends of the type that found their other end.
type ExpectLinks struct {
	LinkType string `json:"link_type"`
	Matched  int    `json:"matched"`
}

// ExpectAbsent names one thing that must not come out: no object of the type, no matched link of the type or no problem of the kind.
type ExpectAbsent struct {
	ObjectType string `json:"object_type,omitempty"`
	LinkType   string `json:"link_type,omitempty"`
	Problem    string `json:"problem,omitempty"`
}

// SampleTestResult is the verdict on one test.
type SampleTestResult struct {
	Name     string   `json:"name"`
	Passed   bool     `json:"passed"`
	Failures []string `json:"failures,omitempty"`
}

// RunSampleTests runs the tests of the mapping of the plan, in the order of their names. maxRows bounds the rows of a dataset of one
// test (0 takes the default of a preview).
func RunSampleTests(p *Plan, maxRows int) []SampleTestResult {
	if maxRows <= 0 {
		maxRows = 1000
	}
	names := make([]string, 0, len(p.Mapping.Tests))
	for n := range p.Mapping.Tests {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]SampleTestResult, 0, len(names))
	for _, name := range names {
		out = append(out, runSampleTest(p, name, p.Mapping.Tests[name], maxRows))
	}
	return out
}

func runSampleTest(p *Plan, name string, t SampleTest, maxRows int) SampleTestResult {
	res := SampleTestResult{Name: name}
	if t.Mode != "" && t.Mode != SampleModeContains && t.Mode != SampleModeExact {
		res.Failures = append(res.Failures, fmt.Sprintf("the mode of a test is %s or %s, not %q", SampleModeContains, SampleModeExact, t.Mode))
		return res
	}
	samples := map[string][]any{}
	for id, raws := range t.Input {
		for _, raw := range raws {
			var v any
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			if err := dec.Decode(&v); err != nil {
				res.Failures = append(res.Failures, fmt.Sprintf("a row of the dataset %s is no JSON value", id))
				return res
			}
			samples[id] = append(samples[id], v)
		}
	}
	sp, err := PreviewSamples(p, samples, maxRows)
	if err != nil {
		res.Failures = append(res.Failures, err.Error())
		return res
	}
	res.Failures = judgeSample(t, sp)
	res.Passed = len(res.Failures) == 0
	return res
}

// sampleCounts is what the rows made, by name.
type sampleCounts struct {
	objects, links map[string]int
	problems       map[string]bool
}

func countsOf(sp SamplePreview) sampleCounts {
	c := sampleCounts{objects: map[string]int{}, links: map[string]int{}, problems: map[string]bool{}}
	for _, d := range sp.Datasets {
		for _, f := range d.Feeds {
			c.objects[f.ObjectType] += f.Distinct
		}
	}
	for _, l := range sp.Links {
		c.links[l.LinkType] += l.Matched
	}
	for _, pb := range sp.Problems {
		c.problems[pb.Kind] = true
	}
	return c
}

// judgeSample compares what the rows made with what the test expects.
func judgeSample(t SampleTest, sp SamplePreview) []string {
	c := countsOf(sp)
	fails := judgeObjects(t.Expect.Objects, c)
	fails = append(fails, judgeLinks(t.Expect.Links, c)...)
	fails = append(fails, judgeProblems(t.Expect.Problems, c)...)
	fails = append(fails, judgeAbsent(t.Expect.Absent, c)...)
	if t.Mode == SampleModeExact {
		fails = append(fails, judgeExact(t.Expect, c)...)
	}
	return fails
}

func judgeObjects(list []ExpectObjects, c sampleCounts) []string {
	var fails []string
	for _, e := range list {
		got := c.objects[e.ObjectType]
		switch {
		case e.Count != nil && got != *e.Count:
			fails = append(fails, fmt.Sprintf("expected %d object(s) of the type %s and the rows make %d", *e.Count, e.ObjectType, got))
		case e.Count == nil && e.Min != nil && got < *e.Min:
			fails = append(fails, fmt.Sprintf("expected at least %d object(s) of the type %s and the rows make %d", *e.Min, e.ObjectType, got))
		case e.Count == nil && e.Min == nil && got == 0:
			fails = append(fails, fmt.Sprintf("expected objects of the type %s and the rows make none", e.ObjectType))
		}
	}
	return fails
}

func judgeLinks(list []ExpectLinks, c sampleCounts) []string {
	var fails []string
	for _, e := range list {
		if got := c.links[e.LinkType]; got != e.Matched {
			fails = append(fails, fmt.Sprintf("expected %d matched link end(s) of the type %s and the rows make %d", e.Matched, e.LinkType, got))
		}
	}
	return fails
}

func judgeProblems(kinds []string, c sampleCounts) []string {
	var fails []string
	for _, k := range kinds {
		if !c.problems[k] {
			fails = append(fails, fmt.Sprintf("expected a problem of the kind %s and the rows give none", k))
		}
	}
	return fails
}

func judgeAbsent(list []ExpectAbsent, c sampleCounts) []string {
	var fails []string
	for _, a := range list {
		switch {
		case a.ObjectType != "" && c.objects[a.ObjectType] > 0:
			fails = append(fails, fmt.Sprintf("objects of the type %s must not come out and the rows make %d", a.ObjectType, c.objects[a.ObjectType]))
		case a.LinkType != "" && c.links[a.LinkType] > 0:
			fails = append(fails, fmt.Sprintf("links of the type %s must not come out and the rows make %d", a.LinkType, c.links[a.LinkType]))
		case a.Problem != "" && c.problems[a.Problem]:
			fails = append(fails, fmt.Sprintf("a problem of the kind %s must not come out", a.Problem))
		}
	}
	return fails
}

// judgeExact finds what the rows made and the test does not list.
func judgeExact(e SampleExpect, c sampleCounts) []string {
	listedObjects, listedLinks, listedProblems := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, o := range e.Objects {
		listedObjects[o.ObjectType] = true
	}
	for _, l := range e.Links {
		listedLinks[l.LinkType] = true
	}
	for _, k := range e.Problems {
		listedProblems[k] = true
	}
	fails := exactRest("object type", c.objects, listedObjects)
	fails = append(fails, exactRest("link type", c.links, listedLinks)...)
	var rest []string
	for k := range c.problems {
		if !listedProblems[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	if len(rest) > 0 {
		fails = append(fails, "the test is exact and the rows give problems it does not list: "+strings.Join(rest, ", "))
	}
	return fails
}

func exactRest(what string, got map[string]int, listed map[string]bool) []string {
	var rest []string
	for k, n := range got {
		if n > 0 && !listed[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	if len(rest) == 0 {
		return nil
	}
	return []string{"the test is exact and the rows make a " + what + " it does not list: " + strings.Join(rest, ", ")}
}
