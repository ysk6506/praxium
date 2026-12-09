package ingest

import (
	"strings"
	"testing"
)

func roProbe(fields map[string]string) Row { return Row{Key: "k1", Fields: fields} }

func roRun(t *testing.T, ops string, fields map[string]string) Row {
	t.Helper()
	m, err := ParseMapping(strings.NewReader(`{"refinements":[{"id":"r1","input":"d","ops":[` + ops + `]}],"feeds":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	kept, dropped := refineRows(m.Refinements[0], []Row{roProbe(fields)})
	if len(kept) != 1 || len(dropped) != 0 {
		t.Fatalf("kept %d, dropped %d", len(kept), len(dropped))
	}
	return kept[0]
}

// [REQ-115]
// The six operations that make or change columns each read one row and give one row, with the cells the design says.
func TestRefineOpsMakeAndChangeTheColumnsOfARow(t *testing.T) {
	cases := []struct {
		name string
		ops  string
		in   map[string]string
		want map[string]string
	}{
		{"split_column cuts at the separator, the last column keeps the rest", `{"op":"split_column","column":"fqdn","separator":".","into":["host","domain"]}`,
			map[string]string{"fqdn": "web-1.dc1.example.test"}, map[string]string{"fqdn": "web-1.dc1.example.test", "host": "web-1", "domain": "dc1.example.test"}},
		{"split_column leaves the columns of a missing part empty", `{"op":"split_column","column":"fqdn","separator":".","into":["host","domain"]}`,
			map[string]string{"fqdn": "web-1"}, map[string]string{"fqdn": "web-1", "host": "web-1", "domain": ""}},
		{"select_rename keeps and renames", `{"op":"select_rename","columns":["a","b"],"rename":{"b":"beta"}}`,
			map[string]string{"a": "1", "b": "2", "c": "3"}, map[string]string{"a": "1", "beta": "2"}},
		{"select_rename with no columns renames all of them", `{"op":"select_rename","rename":{"b":"beta"}}`,
			map[string]string{"a": "1", "b": "2"}, map[string]string{"a": "1", "beta": "2"}},
		{"cast writes an integer as its tidy text", `{"op":"cast","column":"n","to":"integer"}`, map[string]string{"n": " 12.0 "}, map[string]string{"n": "12"}},
		{"cast leaves a cell that is no integer to the attribute that reads it", `{"op":"cast","column":"n","to":"integer"}`, map[string]string{"n": "many"}, map[string]string{"n": "many"}},
		{"cast writes a boolean", `{"op":"cast","column":"n","to":"boolean"}`, map[string]string{"n": "Yes"}, map[string]string{"n": "true"}},
		{"cast writes an address as its tidy text", `{"op":"cast","column":"n","to":"ipv4_address"}`, map[string]string{"n": "010.001.002.003"}, map[string]string{"n": "10.1.2.3"}},
		{"cast writes a time in UTC", `{"op":"cast","column":"n","to":"time"}`, map[string]string{"n": "2031-03-14 09:30:00"}, map[string]string{"n": "2031-03-14T09:30:00Z"}},
		{"regex_extract takes the groups", `{"op":"regex_extract","column":"name","pattern":"^([a-z]+)-(\\d+)$","into":["site","no"]}`,
			map[string]string{"name": "dc-12"}, map[string]string{"name": "dc-12", "site": "dc", "no": "12"}},
		{"regex_extract leaves the columns empty when the cell does not match", `{"op":"regex_extract","column":"name","pattern":"^([a-z]+)-(\\d+)$","into":["site","no"]}`,
			map[string]string{"name": "nope"}, map[string]string{"name": "nope", "site": "", "no": ""}},
		{"concat joins the columns", `{"op":"concat","columns":["a","b"],"separator":"/","into":["ab"]}`,
			map[string]string{"a": " x ", "b": "y"}, map[string]string{"a": " x ", "b": "y", "ab": "x/y"}},
		{"concat of a missing part is empty", `{"op":"concat","columns":["a","b"],"separator":"/","into":["ab"]}`,
			map[string]string{"a": "x", "b": " "}, map[string]string{"a": "x", "b": " ", "ab": ""}},
		{"lookup_replace into a new column", `{"op":"lookup_replace","column":"c","table":{"a":"Alpha"},"into":["name"]}`,
			map[string]string{"c": "a"}, map[string]string{"c": "a", "name": "Alpha"}},
		{"lookup_replace in place keeps a cell the table does not have", `{"op":"lookup_replace","column":"c","table":{"a":"Alpha"}}`,
			map[string]string{"c": "z"}, map[string]string{"c": "z"}},
		{"lookup_replace gives a cell the table does not have the default", `{"op":"lookup_replace","column":"c","table":{"a":"Alpha"},"default":"unknown"}`,
			map[string]string{"c": "z"}, map[string]string{"c": "unknown"}},
		{"lookup_replace leaves an empty cell empty", `{"op":"lookup_replace","column":"c","table":{"a":"Alpha"},"default":"unknown"}`,
			map[string]string{"c": ""}, map[string]string{"c": ""}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got := roRun(t, tt.ops, tt.in)
			if len(got.Fields) != len(tt.want) {
				t.Fatalf("fields %v, want %v", got.Fields, tt.want)
			}
			for k, v := range tt.want {
				if got.Fields[k] != v {
					t.Errorf("%s = %q, want %q (fields %v)", k, got.Fields[k], v, got.Fields)
				}
			}
		})
	}
}

// [REQ-115]
// A row a filter drops is not used for anything (ADR-0170): the operations that change columns after the filter work on the rows
// that are left, and say which operation dropped the other; the input rows are never changed.
func TestRefineOpsWorkOnTheRowsThatAreLeftAfterAFilter(t *testing.T) {
	m, err := ParseMapping(strings.NewReader(`{"refinements":[{"id":"r1","input":"d","ops":[{"op":"filter","column":"a","in":["keep"]},
		{"op":"concat","columns":["a","b"],"separator":"-","into":["ab"]}]}],"feeds":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	in := []Row{roProbe(map[string]string{"a": "keep", "b": "1"}), {Key: "k2", Fields: map[string]string{"a": "drop", "b": "2"}}}
	kept, dropped := refineRows(m.Refinements[0], in)
	if len(kept) != 1 || kept[0].Fields["ab"] != "keep-1" || dropped["k2"] != "r1#1" || len(dropped) != 1 {
		t.Fatalf("kept %+v, dropped %v", kept, dropped)
	}
	if _, touched := in[0].Fields["ab"]; touched {
		t.Fatal("the input row was changed")
	}
}

// [REQ-115]
// The mistakes of these operations are found when the mapping is compiled, with the place of the field.
func TestRefineOpsTheirMistakesAreFoundWhenTheMappingIsCompiled(t *testing.T) {
	op := func(o string) string { return deWithRefinement(`{"id":"r1","input":"ds_racks","ops":[` + o + `]}`) }
	cases := []struct{ name, op, at, want string }{
		{"split without a separator", `{"op":"split_column","column":"rack_name","into":["a","b"]}`, "/refinements/0/ops/0/separator", "needs a separator"},
		{"split into one column", `{"op":"split_column","column":"rack_name","separator":"-","into":["a"]}`, "/refinements/0/ops/0/into", "at least two"},
		{"a column that exists", `{"op":"split_column","column":"rack_name","separator":"-","into":["asset_id","b"]}`, "/refinements/0/ops/0/into", "already exists"},
		{"a pattern that does not compile", `{"op":"regex_extract","column":"rack_name","pattern":"(","into":["a"]}`, "/refinements/0/ops/0/pattern", "does not compile"},
		{"groups and columns that differ", `{"op":"regex_extract","column":"rack_name","pattern":"(a)(b)","into":["a"]}`, "/refinements/0/ops/0/into", "2 groups"},
		{"a type that cast does not write", `{"op":"cast","column":"total_u","to":"text"}`, "/refinements/0/ops/0/to", "the value types are"},
		{"a field the operation does not read", `{"op":"cast","column":"total_u","to":"integer","value":"1"}`, "/refinements/0/ops/0/value", "does not read"},
		{"concat of one column", `{"op":"concat","columns":["rack_name"],"into":["x"]}`, "/refinements/0/ops/0/columns", "at least two"},
		{"a rename of a column that is not kept", `{"op":"select_rename","columns":["asset_id"],"rename":{"rack_name":"x"}}`, "/refinements/0/ops/0/rename", "not one of the columns kept"},
		{"a lookup without a table", `{"op":"lookup_replace","column":"rack_name"}`, "/refinements/0/ops/0/table", "needs a table"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			text := deCompileText(t, op(tt.op))
			found := false
			for _, e := range strings.Split(text.Error(), "\n") {
				found = found || strings.Contains(e, tt.want)
			}
			if !found {
				t.Fatalf("want %q in %s", tt.want, text)
			}
			for _, e := range text.List {
				if strings.Contains(e.Message, tt.want) && e.Pointer != tt.at {
					t.Errorf("at %q, want %q", e.Pointer, tt.at)
				}
			}
		})
	}
}

// [REQ-115]
// A feed reads the columns a refinement made, under the names it gave them, and a column the refinement left out is not there.
func TestRefineOpsAFeedReadsTheColumnsARefinementMade(t *testing.T) {
	mapping := strings.Replace(mappingJSON, `"dataset":"ds_racks"`, `"dataset":"r_racks"`, 1)
	mapping = strings.Replace(mapping, `{"attribute":"name","column":"rack_name"}`, `{"attribute":"name","column":"rack_title"}`, 1)
	mapping = `{"refinements":[{"id":"r_racks","input":"ds_racks","ops":[
	  {"op":"split_column","column":"rack_name","separator":"-","into":["kind","unit"]},
	  {"op":"lookup_replace","column":"unit","table":{"a":"Alpha","b":"Bravo"},"into":["unit_name"]},
	  {"op":"concat","columns":["kind","unit_name"],"separator":"/","into":["title"]},
	  {"op":"cast","column":"total_u","to":"integer"},
	  {"op":"select_rename","columns":["asset_id","title","total_u"],"rename":{"title":"rack_title"}}]}],` + strings.TrimPrefix(mapping, "{")
	r := newRig(t, sourceJSON, mapping)
	r.files["ds_racks"], r.files["ds_servers"], r.files["ds_vms"] = racksV1, serversV1, vmsV1
	rep := r.run()
	if len(rep.Problems) != 0 {
		t.Fatalf("problems %+v", rep.Problems)
	}
	rows := r.rows()
	for _, name := range []string{"rack/Alpha", "rack/Bravo"} {
		if _, ok := rows[name]; !ok {
			t.Errorf("no object %q: %v", name, rows)
		}
	}
	// the feed may not read a column the refinement left out
	bad := strings.Replace(mapping, `{"attribute":"asset_tag","column":"asset_id"}`, `{"attribute":"asset_tag","column":"rack_name"}`, 1)
	if text := deCompileText(t, bad); !strings.Contains(text.Error(), "rack_name") {
		t.Errorf("a column the refinement left out was read: %s", text)
	}
}
