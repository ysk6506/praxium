package ingest

import "testing"

// pcFeed is a feed that reads the dataset or refinement and makes racks by the column rack, its name from the column.
func pcFeed(id, dataset, column string, creates bool) string {
	c := "true"
	if !creates {
		c = "false"
	}
	return `{"id":"` + id + `","dataset":"` + dataset + `","object_type":"Rack","creates_objects":` + c + `,"basis":"declared",
 "attributes":[{"attribute":"name","column":"` + column + `"}],
 "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"rack"}],"priority":1}]}`
}

// [REQ-1828]
// What a feed reads is consumed with all that is under it: the inputs of a join, a union and a refinement on a join, and the chain of derived datasets
// over derived datasets, which the plan keeps in the make of the derived dataset and not in the refinement. A dataset nothing leads to is not.
func TestPcConsumesFollowsRefinementsAndDerivedDatasetsDownToTheDatasets(t *testing.T) {
	join := `{"id":"r_j","input":"ds_a","ops":[{"op":"join","with":"ds_b","on":[{"left":"rack","right":"rack"}],"columns":["id"],"rename":{"id":"other"}}]}`
	for name, c := range map[string]struct {
		refinements string
		feeds       string
		consumed    []string
		not         []string
	}{
		"a feed reads a dataset": {``, pcFeed("f", "ds_r", "room", true), []string{"ds_r"}, []string{"ds_a", "ds_b", "ds_kv"}},
		"a join":                 {join, pcFeed("f", "r_j", "name", true), []string{"ds_a", "ds_b"}, []string{"ds_r", "ds_kv"}},
		"a union": {`{"id":"r_u","input":"ds_a","ops":[{"op":"union","inputs":["ds_b"]}]}`, pcFeed("f", "r_u", "name", true),
			[]string{"ds_a", "ds_b"}, []string{"ds_r", "ds_kv"}},
		"a refinement on a join": {join + `,{"id":"r_top","input":"r_j","ops":[{"op":"fill_empty","column":"name","value":"-"}]}`, pcFeed("f", "r_top", "name", true),
			[]string{"ds_a", "ds_b"}, []string{"ds_r", "ds_kv"}},
		"a derived dataset on a derived one": {`{"id":"r_u","input":"ds_a","ops":[{"op":"union","inputs":["ds_b"]}]},` +
			`{"id":"r_j2","input":"r_u","ops":[{"op":"join","with":"ds_r","on":[{"left":"rack","right":"rack"}],"columns":["room"]}]}`,
			pcFeed("f", "r_j2", "name", true), []string{"ds_a", "ds_b", "ds_r"}, []string{"ds_kv"}},
		"a feed that makes no objects reads its dataset": {``, pcFeed("f", "ds_r", "room", true) + `,` + pcFeed("g", "ds_a", "name", false),
			[]string{"ds_r", "ds_a"}, []string{"ds_b", "ds_kv"}},
	} {
		plan, err := sxCompile(t, dvSource, `{"refinements":[`+c.refinements+`],"feeds":[`+c.feeds+`]}`, true)
		if err != nil {
			t.Fatalf("%s: compile: %v", name, err)
		}
		for _, id := range c.consumed {
			if !plan.Consumes(id) {
				t.Errorf("%s: %s is not consumed", name, id)
			}
		}
		for _, id := range c.not {
			if plan.Consumes(id) {
				t.Errorf("%s: %s is consumed", name, id)
			}
		}
	}
}
