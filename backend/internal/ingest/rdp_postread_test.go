package ingest

import (
	"context"
	"strings"
	"testing"
)

// [REQ-411] A dataset that is read with POST says so in the receiving, in the report of the run and in the contract; a method that is neither
// GET nor POST is a definition error.
func TestPostReadIsSaidInTheReceivingAndTheReportOfARun(t *testing.T) {
	plan := sxScalePlan(t, sourceJSON, mappingJSON)
	for i := range plan.Source.Datasets {
		if plan.Source.Datasets[i].ID == "ds_racks" {
			plan.Source.Datasets[i].PostReads = true
		}
	}
	script := sxScript{pages: []Page{{Dataset: "ds_racks", Last: true, End: Completeness{Complete: true}}}}
	rep, err := Intake{Reader: script, Sink: &sxMemory{}, Plan: plan}.Run(context.Background())
	if err != nil || len(rep.Datasets) != 1 || !rep.Datasets[0].PostRead {
		t.Fatalf("a dataset that reads with POST says so: %+v %v", rep, err)
	}
	r := RunReportOf(RunTotals{Receive: []ReceivedDataset{{Dataset: "ds_racks", PostRead: true, Coverage: CoverageComplete}, {Dataset: "ds_other", Coverage: CoverageComplete}}}, nil)
	if !r.Datasets[0].PostRead || r.Datasets[1].PostRead {
		t.Fatalf("the report says it for that dataset only: %+v", r.Datasets)
	}
}

func TestAMethodThatIsNeitherGetNorPostIsADefinitionError(t *testing.T) {
	doc := `{"id":"src_api","adapter":"http","connection":{"base_url":"https://api.example.test"},"datasets":[
 {"id":"ds_a","request":{"method":"PUT","path":"/a"},"natural_key":["id"],"columns":[{"name":"id"}]}]}`
	_, err := ParseAdapterSource(strings.NewReader(doc))
	if err == nil || !strings.Contains(err.Error(), "neither GET nor POST") {
		t.Fatalf("%v", err)
	}
}

// [REQ-412] The definition of an http source keeps a request to its base_url: a path that leaves it, and a header the adapter owns, are definition errors.
func TestHTTPDefinitionRefusesAPathThatLeavesTheBaseAndAHeaderTheAdapterOwns(t *testing.T) {
	src := func(path, headers string) string {
		return `{"id":"src_api","adapter":"http","connection":{"base_url":"https://api.example.test"` + headers + `},"datasets":[
 {"id":"ds_a","request":{"path":"` + path + `"},"natural_key":["id"],"columns":[{"name":"id"}]}]}`
	}
	if _, err := ParseAdapterSource(strings.NewReader(src("/a", ""))); err != nil {
		t.Fatalf("a plain path is fine: %v", err)
	}
	for _, path := range []string{"a", "//other.example.test/a", `/a\\b`, "/a?x=1", "/a#top", "https://other.example.test/a"} {
		if _, err := ParseAdapterSource(strings.NewReader(src(path, ""))); err == nil {
			t.Errorf("the path %q leaves the base_url and is refused", path)
		}
	}
	for _, h := range []string{"Host", "Cookie", "Proxy-Authorization", "Accept-Encoding", "Content-Length", "Transfer-Encoding", "Connection", "X-HTTP-Method-Override", "X-Method-Override"} {
		if _, err := ParseAdapterSource(strings.NewReader(src("/a", `,"headers":{"`+h+`":"x"}`))); err == nil {
			t.Errorf("the header %s is the adapter's and is refused", h)
		}
	}
}
