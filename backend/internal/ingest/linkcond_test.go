package ingest

import (
	"strings"
	"testing"
)

const lcMountedIn = `{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_server","columns":["serial"]},"to":{"feed":"f_rack","columns":["asset_id"]},"basis":"declared"`

func lcRig(t *testing.T, links string) *rig {
	t.Helper()
	r := laRig(t, links, "SV1,sn100,Zorvane,RK1,on,U42,,,,\nSV2,sn200,Zorvane,RK2,off,44,,,,\nSV3,sn300,Zorvane,RK2,off,,,,,\n")
	return r
}

// [REQ-116]
// in_list: a row of the From feed whose key is in the list makes the link to the object of the To feed that the target names; the others make none.
func TestLinkConditionInListLinksTheListedRowsToTheTarget(t *testing.T) {
	def := lcMountedIn + `,"condition":"in_list","values":["sn100"," sn300 "],"target":"RK2"}`
	r := lcRig(t, def)
	rep := r.run()
	if len(rep.Problems) != 0 || rep.Links != 2 {
		t.Fatalf("links %d, problems %+v", rep.Links, rep.Problems)
	}
	for _, name := range []string{"SV1", "SV3"} {
		if links := linksOf(r, name); len(links) != 1 {
			t.Errorf("%s has links %+v, want the one to the target", name, links)
		}
	}
	if links := linksOf(r, "SV2"); len(links) != 0 {
		t.Errorf("SV2 is not in the list and has links %+v", links)
	}
	if links := linksOf(r, "rack-b"); len(links) != 2 {
		t.Errorf("the target has links %+v, want two", links)
	}
}

// [REQ-116]
// in_list: a target that no row of the To feed has is a problem of each listed row, with the key it looked for.
func TestLinkConditionInListTellsATargetNoRowHas(t *testing.T) {
	r := lcRig(t, lcMountedIn+`,"condition":"in_list","values":["sn100"],"target":"RK9"}`)
	rep := r.run()
	found := false
	for _, p := range rep.Problems {
		found = found || (p.Kind == ProblemLinkTarget && strings.Contains(p.Reason, `"RK9"`))
	}
	if rep.Links != 0 || !found {
		t.Fatalf("links %d, problems %+v", rep.Links, rep.Problems)
	}
}

// [REQ-116]
// slot_matches: the container and the slot are the key; a slot is compared as a position, so U42, u42, 042 and 42 are one.
func TestLinkConditionSlotMatchesTheContainerAndTheSlotAsAPosition(t *testing.T) {
	def := `{"id":"l_slot","link_type":"MOUNTED_IN","from":{"feed":"f_server","columns":["rack_asset_id","position_u"]},"to":{"feed":"f_rack","columns":["asset_id","total_u"]},"condition":"slot_matches","basis":"declared"}`
	r := lcRig(t, def)
	rep := r.run()
	if rep.Links != 1 || len(linksOf(r, "SV1")) != 1 {
		t.Fatalf("links %d: SV1 (RK1, U42) matches the rack RK1 with 42; problems %+v", rep.Links, rep.Problems)
	}
	var missing int
	for _, p := range rep.Problems {
		if p.Kind == ProblemLinkTarget {
			missing++
		}
	}
	if missing != 1 { // SV2 stands at 44 of RK2, which has 45; SV3 has no slot and makes no link and no problem
		t.Fatalf("problems %+v, want one link target problem", rep.Problems)
	}
	for in, want := range map[string]string{"U42": "42", "u42": "42", " 042 ": "42", "42": "42", "A7": "A7"} {
		if got, ok := slotText(in); !ok || got != want {
			t.Errorf("slotText(%q) = %q, want %q", in, got, want)
		}
	}
}

// [REQ-116]
// The conditions the design has and this build does not are refused by name, and the fields a condition needs or does not read are told.
func TestLinkConditionsTheirMistakesAreFoundWhenTheMappingIsCompiled(t *testing.T) {
	cases := []struct{ name, def, want string }{
		{"a condition that is none of the design", lcMountedIn + `,"condition":"nearby"}`, "is not in this build (same_key, slot_matches, in_list, in_range, same_parent, follow_link)"},
		{"slot_matches with one column", lcMountedIn + `,"condition":"slot_matches"}`, "reads two columns on each end"},
		{"in_list without values", lcMountedIn + `,"condition":"in_list","target":"RK2"}`, "needs the keys that are listed"},
		{"in_list without a target", lcMountedIn + `,"condition":"in_list","values":["sn100"]}`, "needs the key of the To feed"},
		{"values of another condition", lcMountedIn + `,"condition":"same_key","values":["sn100"]}`, "does not read values"},
		{"a target of another condition", lcMountedIn + `,"condition":"slot_matches","target":"RK2"}`, "does not read a target"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			text := deCompileText(t, laMapping(tt.def))
			if !strings.Contains(text.Error(), tt.want) {
				t.Fatalf("want %q in %s", tt.want, text)
			}
		})
	}
}
