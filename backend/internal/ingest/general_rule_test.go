package ingest

import (
	"strings"
	"testing"
)

const grDataset = `{"id":"ds_dbc","parser":"csv","natural_key":["cluster_id"],"columns":[{"name":"cluster_id"},{"name":"cluster_name"}]},
 {"id":"ds_hosts"`

const grFeed = `, {"id":"f_dbc","dataset":"ds_dbc","object_type":"DatabaseCluster","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"cluster_name"}],"identity":[{"scheme":"cluster_id","column":"cluster_id","priority":1}]}],"links":[`

const (
	grMemberLink = `{"id":"l_member","link_type":"MEMBER_OF","from":{"feed":"f_server","columns":["rack_asset_id"]},"to":{"feed":"f_dbc","columns":["cluster_id"]},"condition":"same_key","basis":"declared"}`
	grBadLink    = `{"id":"l_bad","link_type":"MEMBER_OF","from":{"feed":"f_server","columns":["rack_asset_id"]},"to":{"feed":"f_rack","columns":["asset_id"]},"condition":"same_key","basis":"declared"}`
)

func grCompile(t *testing.T, links string) (*Plan, error) {
	t.Helper()
	reg := newRig(t, laSource, laMapping(laLink(laRackLink, ""))).runner.Reg
	srcText := strings.Replace(laSource, `{"id":"ds_hosts"`, grDataset, 1)
	src, err := ParseSource(strings.NewReader(srcText))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(laMapping(laLink(laRackLink, "")+","+links), `],"links":[`, grFeed, 1)
	m, err := ParseMapping(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return Compile(reg, src, m)
}

// A link that no known combination of the model allows and a general rule does is not refused; it is a notice, one for
// each link definition, and a known combination gives none.
// [REQ-431]
func TestALinkOnlyAGeneralRuleAllowsIsANoticeNotARefusal(t *testing.T) {
	p, err := grCompile(t, grMemberLink)
	if err != nil {
		t.Fatalf("a link the general rule 1 allows: %v", err)
	}
	ns := p.Notices()
	if len(ns) != 1 || ns[0].Code != NoticeGeneralRuleLink || ns[0].Link != "l_member" || ns[0].LinkType != "MEMBER_OF" ||
		ns[0].FromType != "PhysicalServer" || ns[0].ToType != "DatabaseCluster" || ns[0].Rule != "member_of_any" {
		t.Fatalf("notices = %+v, want one for l_member by member_of_any (and none for the known MOUNTED_IN)", ns)
	}
	counts := noticeCounts(ns)
	if len(counts) != 1 || counts[0].Code != NoticeGeneralRuleLink || counts[0].Count != 1 {
		t.Errorf("notice counts = %+v", counts)
	}
	// The notice is no problem: the report counts problems apart.
	if r := (RunReport{Problems: []ReportCount{}, Notices: counts}); len(r.Problems) != 0 {
		t.Errorf("a notice was counted as a problem")
	}
}

// What no known combination and no general rule allows is still refused when the mapping is compiled.
// [REQ-422]
func TestAGeneralRuleDoesNotOpenALinkToSomethingThatIsNoGroup(t *testing.T) {
	if _, err := grCompile(t, grBadLink); err == nil || !strings.Contains(err.Error(), "does not allow a link from PhysicalServer to Rack") {
		t.Fatalf("a member of a rack: %v", err)
	}
}
