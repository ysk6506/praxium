package ingest

import (
	"strings"
	"testing"
)

// The link conditions that look at two rows (REQ-116, ADR-0196): in_range, same_parent and follow_link are compiled into a derived dataset of pairs, a
// feed over it and a same_key link, and the pairs say which row of the other side each row has.

const lkSource = `{"id":"src_lk","name":"lk","adapter":"file","datasets":[
 {"id":"ds_srv","parser":"csv","natural_key":["id"],"columns":[{"name":"id"},{"name":"serial"},{"name":"ip"},{"name":"asset_no"},{"name":"stack"},{"name":"rack_id"}]},
 {"id":"ds_rack","parser":"csv","natural_key":["rack"],"columns":[{"name":"rack"},{"name":"net"},{"name":"lo"},{"name":"hi"},{"name":"twin"}]}
]}`

const lkFeeds = `"feeds":[
 {"id":"f_srv","dataset":"ds_srv","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"system_uuid","column":"serial"},{"attribute":"name","column":"id"}],
  "identity":[{"components":[{"property":"system_uuid","column":"serial"}],"priority":1}]},
 {"id":"f_rack","dataset":"ds_rack","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"asset_tag","column":"rack"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"rack"}],"priority":1}]}]`

func lkMapping(links string) string {
	return `{` + lkFeeds + `,"links":[` + links + `]}`
}

const (
	lkRange  = `{"id":"l_net","link_type":"MOUNTED_IN","from":{"feed":"f_srv","columns":["ip"]},"to":{"feed":"f_rack","columns":["net"]},"condition":"in_range","range":"cidr","key_type":"ipv4_address","basis":"declared"}`
	lkSpan   = `{"id":"l_span","link_type":"MOUNTED_IN","from":{"feed":"f_srv","columns":["asset_no"]},"to":{"feed":"f_rack","columns":["lo","hi"]},"condition":"in_range","range":"span","key_type":"integer","basis":"declared"}`
	lkParent = `{"id":"l_stack","link_type":"POSSIBLY_SAME_AS","from":{"feed":"f_srv","columns":["stack"]},"to":{"feed":"f_srv","columns":["stack"]},"condition":"same_parent","basis":"declared"}`
	lkMount  = `{"id":"l_mount","link_type":"MOUNTED_IN","from":{"feed":"f_srv","columns":["rack_id"]},"to":{"feed":"f_rack","columns":["rack"]},"condition":"same_key","basis":"declared"}`
	lkFollow = `{"id":"l_twin","link_type":"POSSIBLY_SAME_AS","from":{"feed":"f_srv","columns":["twin"]},"to":{"feed":"f_rack","columns":["rack"]},"condition":"follow_link","via":"l_mount","basis":"declared"}`
)

func lkPlan(t *testing.T, links ...string) *Plan {
	t.Helper()
	plan, err := sxCompile(t, lkSource, lkMapping(strings.Join(links, ",")), true)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	return plan
}

func lkRun(t *testing.T, plan *Plan, srv, rack string, in Intake) (map[string]map[string]string, IntakeReport) {
	t.Helper()
	return dvRun(t, plan, sxTexts{"ds_srv": "id,serial,ip,asset_no,stack,rack_id\n" + srv, "ds_rack": "rack,net,lo,hi,twin\n" + rack}, in)
}

const (
	lkServers = "s1,sn1,10.1.2.7,15,st1,rk1\ns2,sn2,10.1.3.200,35,st1,rk2\ns3,sn3,10.9.9.9,99,st2,rk2\ns4,sn4,,,,\ns5,sn5,not-an-ip,x,st2,rk9\n"
	lkRacks   = "rk1,10.1.2.0/24,10,20,rk2\nrk2,10.1.3.0/25,30,40,rk1\nrk3,10.1.3.128/25,30,50,\nrk4,bad,9,1,\n"
)

// [REQ-116]
func TestLinkConditionInRangeGivesEveryRowTheRowWhoseRangeHoldsItsValue(t *testing.T) {
	plan := lkPlan(t, lkRange)
	if len(plan.links) != 1 || plan.links[0].def.Condition != ConditionSameKey || plan.links[0].cond == nil || plan.links[0].cond.orig.Condition != ConditionInRange {
		t.Fatalf("%+v", plan.links[0].def)
	}
	rows, rep := lkRun(t, plan, lkServers, lkRacks, Intake{})
	got := rows["l_net-d"]
	for key, want := range map[string]string{
		"s1": "s1|sn1|10.1.2.7|15|st1|rk1|rk1",
		"s2": "s2|sn2|10.1.3.200|35|st1|rk2|rk3",
		"s3": "s3|sn3|10.9.9.9|99|st2|rk2|" + PairNoMatch + "10.9.9.9",
		"s5": "s5|sn5|not-an-ip|x|st2|rk9|" + PairNoMatch + "not-an-ip",
	} {
		if got[key] != want {
			t.Errorf("%s = %q, want %q", key, got[key], want)
		}
	}
	if len(got) != 4 {
		t.Errorf("the row with no value makes no pair: %v", got)
	}
	c := dvDerive(t, rep, "l_net-d")
	if !c.Balanced() || c.Inputs[0].In != 5 || c.Inputs[0].Dropped[DropNoValue] != 1 || c.Inputs[1].In != 4 || c.Inputs[1].Dropped[DropInvalidRange] != 1 {
		t.Fatalf("%+v", c)
	}
	feeds := plan.feeds
	if len(feeds) != 3 || feeds[2].feed.Dataset != "l_net-d" || feeds[2].feed.ObjectType != "PhysicalServer" || plan.links[0].from != feeds[2] || plan.links[0].def.To.Columns[0] != KeyColumn {
		t.Fatalf("the feed of the pairs is after the feeds of the mapping and the link starts at it")
	}
}

// [REQ-116]
func TestLinkConditionInRangeOfSpansAndOfRangesThatOverlap(t *testing.T) {
	plan := lkPlan(t, lkSpan)
	rows, rep := lkRun(t, plan, lkServers, lkRacks, Intake{})
	got := rows["l_span-d"]
	// 15 is in rk1 (10-20), 35 is in rk2 (30-40) and rk3 (30-50): the ranges overlap, 99 is in none, x is no integer
	for key, want := range map[string]string{
		"s1": "s1|sn1|10.1.2.7|15|st1|rk1|rk1",
		"s2": "s2|sn2|10.1.3.200|35|st1|rk2|" + PairAmbiguous + "35",
		"s3": "s3|sn3|10.9.9.9|99|st2|rk2|" + PairNoMatch + "99",
		"s5": "s5|sn5|not-an-ip|x|st2|rk9|" + PairNoMatch + "x",
	} {
		if got[key] != want {
			t.Errorf("%s = %q, want %q", key, got[key], want)
		}
	}
	if c := dvDerive(t, rep, "l_span-d"); !c.Balanced() || c.Inputs[1].Dropped[DropInvalidRange] != 1 {
		t.Fatalf("%+v", c)
	}
}

// [REQ-116]
func TestLinkConditionSameParentPairsEveryRowWithTheOthersOfItsParent(t *testing.T) {
	plan := lkPlan(t, lkParent)
	rows, rep := lkRun(t, plan, lkServers, lkRacks, Intake{})
	got := rows["l_stack-d"]
	want := map[string]string{
		"s1~s2": "s1|sn1|10.1.2.7|15|st1|rk1|s2",
		"s2~s1": "s2|sn2|10.1.3.200|35|st1|rk2|s1",
		"s3~s5": "s3|sn3|10.9.9.9|99|st2|rk2|s5",
		"s5~s3": "s5|sn5|not-an-ip|x|st2|rk9|s3",
	}
	dvWant(t, got, want)
	c := dvDerive(t, rep, "l_stack-d")
	if !c.Balanced() || c.Inputs[0].Dropped[DropNoKey] != 1 || c.Out != 4 {
		t.Fatalf("%+v", c)
	}
}

// [REQ-116]
func TestLinkConditionFollowLinkReadsTheRowTheOtherLinkArrivesAt(t *testing.T) {
	plan := lkPlan(t, lkMount, lkFollow)
	rows, rep := lkRun(t, plan, lkServers, lkRacks, Intake{})
	got := rows["l_twin-d"]
	// s1 is in rk1, whose twin is rk2; s2 and s3 are in rk2, whose twin is rk1; s5 is in rk9 that is none; s4 has no rack
	dvWant(t, got, map[string]string{
		"s1~rk1": "s1|sn1|10.1.2.7|15|st1|rk1|rk2",
		"s2~rk2": "s2|sn2|10.1.3.200|35|st1|rk2|rk1",
		"s3~rk2": "s3|sn3|10.9.9.9|99|st2|rk2|rk1",
	})
	if c := dvDerive(t, rep, "l_twin-d"); !c.Balanced() || c.Out != 3 {
		t.Fatalf("%+v", c)
	}
	if plan.links[1].def.From.Columns[0] != "_link_1" || plan.links[1].def.To.Columns[0] != "rack" {
		t.Fatalf("%+v", plan.links[1].def)
	}
}

// [REQ-116]
// The pairs do not depend on the order, the pages or the spool pieces.
func TestLinkConditionPairsDoNotDependOnOrderPagesOrSpool(t *testing.T) {
	plan := lkPlan(t, lkRange, lkSpan, lkParent, lkMount, lkFollow)
	base, _ := lkRun(t, plan, lkServers, lkRacks, Intake{})
	reversed := func(text string) string {
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
			lines[i], lines[j] = lines[j], lines[i]
		}
		return strings.Join(lines, "\n") + "\n"
	}
	other, _ := lkRun(t, plan, reversed(lkServers), reversed(lkRacks), Intake{SpoolRows: 1, Options: PageOptions{MaxRows: 1}})
	for _, id := range []string{"l_net-d", "l_span-d", "l_stack-d", "l_twin-d"} {
		if len(base[id]) == 0 || strings.Join(dvLines(base[id]), "\n") != strings.Join(dvLines(other[id]), "\n") {
			t.Errorf("%s: %v against %v", id, dvLines(base[id]), dvLines(other[id]))
		}
	}
}

// [REQ-116]
func TestLinkConditionsTheirArgumentsAreCheckedWhenTheMappingIsCompiled(t *testing.T) {
	cases := []struct{ name, def, want string }{
		{"in_range without a range", strings.Replace(lkRange, `"range":"cidr",`, "", 1), "needs range"},
		{"in_range without key_type", strings.Replace(lkRange, `"key_type":"ipv4_address",`, "", 1), "needs key_type"},
		{"cidr of integers", strings.Replace(lkRange, `ipv4_address`, "integer", 1), "ipv4_address"},
		{"span with one column", strings.Replace(lkSpan, `"columns":["lo","hi"]`, `"columns":["lo"]`, 1), "reads 2 column"},
		{"a column that is not there", strings.Replace(lkRange, `"columns":["ip"]`, `"columns":["nope"]`, 1), "nope"},
		{"same_parent of other counts", strings.Replace(lkParent, `"columns":["stack"]},"to"`, `"columns":["stack","rack_id"]},"to"`, 1), "number of columns"},
		{"follow_link without via", strings.Replace(lkFollow, `"via":"l_mount",`, "", 1), "needs via"},
		{"follow_link of itself", strings.Replace(lkFollow, `"via":"l_mount"`, `"via":"l_twin"`, 1), "no other link definition"},
		{"range of another condition", strings.Replace(lkMount, `"condition":"same_key"`, `"condition":"same_key","range":"cidr"`, 1), "does not read a range"},
		{"via of another condition", strings.Replace(lkMount, `"condition":"same_key"`, `"condition":"same_key","via":"x"`, 1), "does not read via"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			links := []string{tt.def}
			if strings.Contains(tt.def, "l_twin") {
				links = []string{lkMount, tt.def}
			}
			_, err := sxCompile(t, lkSource, lkMapping(strings.Join(links, ",")), true)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want %q in %v", tt.want, err)
			}
		})
	}
}

// [REQ-116]
func TestLinkConditionFollowLinkNeedsASameKeyLinkFromTheSameFeed(t *testing.T) {
	other := strings.Replace(lkMount, `"feed":"f_srv"`, `"feed":"f_rack"`, 1)
	other = strings.Replace(other, `"to":{"feed":"f_rack"`, `"to":{"feed":"f_srv"`, 1)
	other = strings.Replace(other, `"columns":["rack_id"]`, `"columns":["twin"]`, 1)
	other = strings.Replace(other, `"columns":["rack"]},"condition"`, `"columns":["serial"]},"condition"`, 1)
	_, err := sxCompile(t, lkSource, lkMapping(other+","+lkFollow), true)
	if err == nil || !strings.Contains(err.Error(), "leaves the From feed") {
		t.Fatalf("%v", err)
	}
}
