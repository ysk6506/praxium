package ingest

import (
	"slices"
	"strings"
	"testing"
)

// The mappings that read the datasets of several sources (REQ-478, ADR-0205). Every helper here starts with msrc, so that none meets a name of
// another test file of this folder.

// msrcSources are the two sources of the tests: src_a gives servers and src_b gives hosts.
func msrcSources() []string {
	return []string{dsetSource("src_a", "ds_servers"), dsetSource("src_b", "ds_hosts")}
}

// [REQ-478]
// A mapping whose feeds read datasets of two sources is compiled into one plan for each source: the plan of a source reads its own datasets by
// their own names, keeps the id of the mapping, and the plans come in the order of the ids of the sources, whatever the order of the documents.
func TestMsrcAMappingThatReadsTwoSourcesIsCompiledIntoAPlanForEachSource(t *testing.T) {
	reg := dsetRegistry(t)
	mapping := dsetMapping("m_x", "", dsetFeed("f_b", "src_b.ds_hosts"), dsetFeed("f_a", "src_a.ds_servers"))
	sources := msrcSources()
	for round := 0; round < 2; round++ {
		plans, err := CompileSet(reg, dsetSet(t, sources, []string{mapping}))
		if err != nil {
			t.Fatal(err)
		}
		if got := dsetPairs(plans); !slices.Equal(got, []string{"src_a/m_x", "src_b/m_x"}) {
			t.Fatalf("round %d: the plans are %v", round, got)
		}
		if f := plans[0].Mapping.Feeds; len(f) != 1 || f[0].ID != "f_a" || f[0].Dataset != "ds_servers" {
			t.Errorf("the plan of the first source reads %+v", f)
		}
		if f := plans[1].Mapping.Feeds; len(f) != 1 || f[0].ID != "f_b" || f[0].Dataset != "ds_hosts" {
			t.Errorf("the plan of the second source reads %+v", f)
		}
		slices.Reverse(sources)
	}
	// the feeds the mapping gave stay where the plans read them: the first feed of the mapping is of the second source
	set := dsetSet(t, msrcSources(), []string{mapping})
	set.Sources[0], set.Sources[1] = set.Sources[1], set.Sources[0]
	plans, err := CompileSet(reg, set)
	if err != nil || !slices.Equal(dsetPairs(plans), []string{"src_a/m_x", "src_b/m_x"}) {
		t.Fatalf("%v %v", dsetPairs(plans), err)
	}
}

// [REQ-478]
// A mapping that names its own source's datasets with no source reads them from that source, and a dataset of another source with it: a refinement
// over a dataset of another source goes with that source, and a slice that no feed reads is left out.
func TestMsrcANameWithNoSourceIsTheMappingsOwnSourceAndARefinementGoesWithItsInput(t *testing.T) {
	reg := dsetRegistry(t)
	refine := `"refinements":[{"id":"r_hosts","input":"src_b.ds_hosts","ops":[{"op":"filter","column":"asset_id","not_empty":true}]},
		{"id":"r_unused","input":"src_b.ds_hosts","ops":[{"op":"filter","column":"asset_id","not_empty":true}]}],`
	mapping := dsetMapping("m_y", refine, dsetFeed("f_a", "ds_servers"), dsetFeed("f_b", "r_hosts"))
	plans, err := CompileSet(reg, dsetSet(t, msrcSources(), []string{mapping}))
	if err != nil || !slices.Equal(dsetPairs(plans), []string{"src_a/m_y", "src_b/m_y"}) {
		t.Fatalf("%v %v", dsetPairs(plans), err)
	}
	b := plans[1].Mapping
	if len(b.Refinements) != 2 || b.Refinements[0].Input != "ds_hosts" || b.Feeds[0].Dataset != "r_hosts" {
		t.Errorf("the plan of the second source reads %+v", b)
	}
	// nothing reads src_b but a refinement no feed reads: it has no plan
	only := dsetMapping("m_z", `"refinements":[{"id":"r_hosts","input":"src_b.ds_hosts","ops":[{"op":"filter","column":"asset_id","not_empty":true}]}],`, dsetFeed("f_a", "src_a.ds_servers"))
	plans, err = CompileSet(reg, dsetSet(t, msrcSources(), []string{only}))
	if err != nil || !slices.Equal(dsetPairs(plans), []string{"src_a/m_z"}) {
		t.Fatalf("%v %v", dsetPairs(plans), err)
	}
}

// [REQ-478]
// A mistake in the part of a mapping that one source reads is told at the place it has in the mapping as it was written, not in the part.
func TestMsrcAMistakeInASliceIsToldAtItsPlaceInTheMapping(t *testing.T) {
	reg := dsetRegistry(t)
	bad := strings.Replace(dsetFeed("f_b", "src_b.ds_hosts"), `"column":"serial_number"}]`, `"column":"no_such_column"}]`, 1)
	if bad == dsetFeed("f_b", "src_b.ds_hosts") {
		t.Fatal("the feed of the test was not changed")
	}
	_, err := CompileSet(reg, dsetSet(t, msrcSources(), []string{dsetMapping("m_x", "", dsetFeed("f_a", "src_a.ds_servers"), bad)}))
	se, ok := SetErrorsOf(err)
	if !ok || len(se.List) == 0 {
		t.Fatalf("no set error: %v", err)
	}
	for _, e := range se.List {
		if e.Name != "m_x" || !strings.HasPrefix(e.Pointer, "/feeds/1/") {
			t.Errorf("the error %+v is not of the second feed of m_x", e)
		}
	}
}

// [REQ-478]
// The plans of one source are put into one plan when a run begins: the feeds of the mappings in the order of the ids of the mappings, whatever the
// order of the documents, and a source with one plan keeps it.
func TestMsrcThePlansOfOneSourceArePutTogetherInTheOrderOfTheIdsOfTheirMappings(t *testing.T) {
	reg := dsetRegistry(t)
	mappings := []string{
		dsetMapping("m_x", "", dsetFeed("f_a", "src_a.ds_servers"), dsetFeed("f_b", "src_b.ds_hosts")),
		dsetMapping("m_a", "", dsetFeed("f_own", "ds_servers")),
	}
	var want string
	for round := 0; round < 2; round++ {
		plans, err := CompileSet(reg, dsetSet(t, msrcSources(), mappings))
		if err != nil {
			t.Fatal(err)
		}
		if got := dsetPairs(plans); len(got) != 3 {
			t.Fatalf("the plans are %v", got)
		}
		merged, err := MergePlansBySource(reg, plans)
		if err != nil || len(merged) != 2 {
			t.Fatalf("%d plans: %v", len(merged), err)
		}
		var feeds []string
		for _, f := range merged[0].Mapping.Feeds {
			feeds = append(feeds, f.ID)
		}
		if got := strings.Join(feeds, " "); got != "f_own f_a" || (want != "" && got != want) {
			t.Errorf("round %d: the feeds of the first source are %s", round, got)
		}
		want = strings.Join(feeds, " ")
		if merged[0].Source.ID != "src_a" || merged[1].Source.ID != "src_b" {
			t.Errorf("the plans are of %s and %s", merged[0].Source.ID, merged[1].Source.ID)
		}
		if n := len(merged[0].IdentifyFeeds(1)); n != 2 {
			t.Errorf("the merged plan has %d feeds for the identification", n)
		}
		// the source with one plan has the one it had
		own := -1
		for i, p := range plans {
			if p.Source.ID == "src_b" {
				own = i
			}
		}
		if merged[1] != plans[own] {
			t.Errorf("the plan of the second source is not the one it had")
		}
		slices.Reverse(mappings)
	}
}

// [REQ-478]
// Compiling the plan of a source again does not add the datasets the plan derived to the datasets of the source twice.
func TestMsrcPutTogetherPlansKeepTheDerivedDatasetsOnce(t *testing.T) {
	reg := dsetRegistry(t)
	join := `"refinements":[{"id":"r_j","input":"ds_servers","ops":[{"op":"join","with":"ds_servers","on":[{"left":"asset_id","right":"asset_id"}],"columns":["serial_number"],"rename":{"serial_number":"serial_2"}}]}],`
	mappings := []string{
		dsetMapping("m_a", join, dsetFeed("f_own", "r_j")),
		dsetMapping("m_x", "", dsetFeed("f_a", "src_a.ds_servers"), dsetFeed("f_b", "src_b.ds_hosts")),
	}
	plans, err := CompileSet(reg, dsetSet(t, msrcSources(), mappings))
	if err != nil {
		t.Fatal(err)
	}
	merged, err := MergePlansBySource(reg, plans)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, d := range merged[0].Source.Datasets {
		if d.Derived() {
			n++
		}
	}
	if n != 1 || len(merged[0].Source.Datasets) != 2 {
		t.Errorf("the merged plan has %d derived datasets among %d", n, len(merged[0].Source.Datasets))
	}
}
