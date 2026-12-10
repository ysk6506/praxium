package pgingestrun

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"strings"
	"testing"
	"time"
)

const dvfDerivedSource = `{"id":"src_dvf","name":"dvf","adapter":"file","datasets":[
 {"id":"ds_a","parser":"csv","natural_key":["id"],"columns":[{"name":"id"},{"name":"tags"}]}]}`

const dvfDerivedMapping = `{"refinements":[{"id":"r_exp","input":"ds_a","ops":[{"op":"expand_rows","column":"tags","separator":";","into":["tag"]}]}],
 "feeds":[{"id":"f_rack","dataset":"r_exp","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"id"},{"attribute":"asset_tag","column":"tag"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"tag"}],"priority":1}]}]}`

// The same rows as the derived dataset gives, written in a dataset of the id the derived one has.
const dvfPlainSource = `{"id":"src_dvf","name":"dvf","adapter":"file","datasets":[
 {"id":"r_exp-d","parser":"csv","natural_key":["id","tag"],"columns":[{"name":"id"},{"name":"tags"},{"name":"tag"}]}]}`

const dvfPlainMapping = `{"feeds":[{"id":"f_rack","dataset":"r_exp","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"id"},{"attribute":"asset_tag","column":"tag"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"tag"}],"priority":1}]}],
 "refinements":[{"id":"r_exp","input":"r_exp-d","ops":[{"op":"filter","column":"tag","not_empty":true}]}]}`

// dvfExpand is what expand_rows makes of the lines of ds_a, as the text of the plain dataset.
func dvfExpand(lines [][2]string) string {
	var b strings.Builder
	b.WriteString("id,tags,tag\n")
	for _, l := range lines {
		seen := map[string]bool{}
		for _, v := range strings.Split(l[1], ";") {
			if v = strings.TrimSpace(v); v != "" && !seen[v] {
				seen[v] = true
				fmt.Fprintf(&b, "%s,%s,%s\n", l[0], l[1], v)
			}
		}
	}
	return b.String()
}

func dvfText(lines [][2]string) string {
	var b strings.Builder
	b.WriteString("id,tags\n")
	for _, l := range lines {
		fmt.Fprintf(&b, "%s,%s\n", l[0], l[1])
	}
	return b.String()
}

// [REQ-115]
// A derived dataset goes through the whole flow like any dataset: after every run of a series (new rows, changed rows, rows that go and wait, rows that come back)
// the KG is the one the same rows give when they are written in a dataset of the same id, and it is what its head says.
func TestDvfADerivedDatasetMakesTheKGThePlainDatasetOfTheSameRowsMakes(t *testing.T) {
	steps := [][][2]string{
		{{"a1", "x;y"}, {"a2", "z"}},
		{{"a1", "x;y;w"}, {"a2", "z"}, {"a3", "q; q ;"}},
		{{"a1", "x"}, {"a3", "q"}},
		{{"a1", "x"}, {"a3", "q"}},
		{{"a1", "x;y"}, {"a3", "q"}},
		{{"a1", "x;y"}, {"a3", "q"}, {"a4", ""}},
	}
	derived := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, dvfDerivedSource, dvfDerivedMapping))
	plain := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, dvfPlainSource, dvfPlainMapping))
	vd, vp := pgingestrig.FlwServerOf(derived, t, "server-a", nil), pgingestrig.FlwServerOf(plain, t, "server-b", nil)
	for n, lines := range steps {
		at := pgingestrig.RdfT0.Add(time.Duration(n) * 13 * time.Hour)
		rd := flwWhole(vd, t, pgingestrig.PgiTexts{"ds_a": dvfText(lines)}, at)
		flwWhole(vp, t, pgingestrig.PgiTexts{"r_exp-d": dvfExpand(lines)}, at)
		got, want := flwHead(vd, t), flwHead(vp, t)
		if !got.Equal(want) {
			t.Errorf("step %d: the derived dataset makes %s and the plain dataset %s", n, flwHashText(got), flwHashText(want))
		}
		var line *struct{ In, Through, Out int }
		for _, d := range rd.Report.Datasets {
			if d.Dataset == "r_exp-d" {
				if d.Derive == nil || !d.Derive.Balanced() {
					t.Fatalf("step %d: %+v", n, d.Derive)
				}
				line = &struct{ In, Through, Out int }{d.Derive.Inputs[0].In, d.Derive.Inputs[0].Through, d.Derive.Out}
			}
		}
		if line == nil || line.In != len(lines) {
			t.Fatalf("step %d: the report has no line of the derived dataset that counts the rows that came: %+v", n, rd.Report.Datasets)
		}
	}
}

// [REQ-115]
// A run that changes one row of a derived dataset recomputes that row and no other.
func TestDvfARunOfAFewChangedRowsOfADerivedDatasetRecomputesOnlyThem(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, dvfDerivedSource, dvfDerivedMapping))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	var lines [][2]string
	for i := 0; i < 20; i++ {
		lines = append(lines, [2]string{fmt.Sprintf("a%02d", i), fmt.Sprintf("t%02da;t%02db", i, i)})
	}
	flwWhole(v, t, pgingestrig.PgiTexts{"ds_a": dvfText(lines)}, pgingestrig.RdfT0)
	lines[3][1] = "t03a;t03c"
	res := flwWhole(v, t, pgingestrig.PgiTexts{"ds_a": dvfText(lines)}, pgingestrig.RdfT0.Add(13*time.Hour))
	d := res.Report.Datasets
	var made, changed, kept int
	for _, x := range d {
		if x.Dataset == "r_exp-d" {
			made, changed, kept = x.Records, x.Modified+x.Added, x.Unchanged
		}
	}
	if made != 40 || changed+kept != 40 || changed > 2 || res.Report.Recompute.Objects > 4 {
		t.Fatalf("40 rows were made again; of them %d changed and %d stayed: %+v", changed, kept, res.Report.Diff)
	}
}

const dvfLinkSource = `{"id":"src_dvl","name":"dvl","adapter":"file","datasets":[
 {"id":"ds_srv","parser":"csv","natural_key":["id"],"columns":[{"name":"id"},{"name":"serial"},{"name":"ip"}]},
 {"id":"ds_rack","parser":"csv","natural_key":["rack"],"columns":[{"name":"rack"},{"name":"net"}]}]}`

const dvfLinkMapping = `{"feeds":[
 {"id":"f_srv","dataset":"ds_srv","object_type":"PhysicalServer","creates_objects":true,"retires_objects":true,"basis":"observed",
  "attributes":[{"attribute":"system_uuid","column":"serial"},{"attribute":"name","column":"id"}],
  "identity":[{"components":[{"property":"system_uuid","column":"serial"}],"priority":1}]},
 {"id":"f_rack","dataset":"ds_rack","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
  "attributes":[{"attribute":"asset_tag","column":"rack"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"rack"}],"priority":1}]}],
 "links":[{"id":"l_net","link_type":"MOUNTED_IN","from":{"feed":"f_srv","columns":["ip"]},"to":{"feed":"f_rack","columns":["net"]},"condition":"in_range","range":"cidr","key_type":"ipv4_address","basis":"declared"}]}`

// [REQ-116]
// in_range through the flow: a link from every server to the rack whose range holds its address, a problem for the address no range holds, and the
// link follows a range that changes.
func TestDvfInRangeLinksTheServerToTheRackWhoseRangeHoldsItsAddress(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, dvfLinkSource, dvfLinkMapping))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	srv := "id,serial,ip\nS1,u1,10.1.2.7\nS2,u2,10.1.3.9\nS3,u3,10.9.9.9\nS4,u4,\n"
	racks := "rack,net\nrk1,10.1.2.0/24\nrk2,10.1.3.0/24\n"
	linkCount := func() int { return s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".link`, s.Ref.KGNo)) }
	res := flwWhole(v, t, pgingestrig.PgiTexts{"ds_srv": srv, "ds_rack": racks}, pgingestrig.RdfT0)
	if n := linkCount(); n != 2 {
		t.Fatalf("%d links: %+v", n, res.Report)
	}
	if got := ctlProblems(s, t); !strings.Contains(got, "l_net-d/S3/link_target_missing") || strings.Contains(got, "S4") || strings.Contains(got, "S1") {
		t.Fatalf("the address no range holds is a problem and the row with no address is none: %q", got)
	}
	// rk2 moves to the range of S3; S2 is held by no range, S3 by rk2
	racks = "rack,net\nrk1,10.1.2.0/24\nrk2,10.9.9.0/24\n"
	flwWhole(v, t, pgingestrig.PgiTexts{"ds_srv": srv, "ds_rack": racks}, pgingestrig.RdfT0.Add(13*time.Hour))
	if n := linkCount(); n != 2 {
		t.Fatalf("%d links after the move", n)
	}
	if got := ctlProblems(s, t); !strings.Contains(got, "l_net-d/S2/link_target_missing") || strings.Contains(got, "/S3/") {
		t.Fatalf("%q", got)
	}
	// two ranges that hold one address make no link and say why
	racks = "rack,net\nrk1,10.1.2.0/24\nrk2,10.9.9.0/24\nrk3,10.9.0.0/16\n"
	flwWhole(v, t, pgingestrig.PgiTexts{"ds_srv": srv, "ds_rack": racks}, pgingestrig.RdfT0.Add(26*time.Hour))
	if got := ctlProblems(s, t); !strings.Contains(got, "l_net-d/S3/link_target_ambiguous") {
		t.Fatalf("%q", got)
	}
	if n := linkCount(); n != 1 {
		t.Fatalf("%d links when the ranges overlap", n)
	}
}

// [REQ-116]
// A series of runs that move the ranges, the addresses and the servers ends in the KG that one run of the last rows makes (the links that were retired on
// the way are gone from both).
func TestDvfInRangeAfterASeriesOfRunsIsTheKGOfOneRunOfTheLastRows(t *testing.T) {
	steps := [][2]string{
		{"id,serial,ip\nS1,u1,10.1.2.7\nS2,u2,10.1.3.9\nS3,u3,10.9.9.9\n", "rack,net\nrk1,10.1.2.0/24\nrk2,10.1.3.0/24\n"},
		{"id,serial,ip\nS1,u1,10.1.2.7\nS2,u2,10.9.9.1\nS3,u3,10.9.9.9\nS4,u4,10.1.3.200\n", "rack,net\nrk1,10.1.2.0/24\nrk2,10.1.3.0/24\nrk3,10.9.9.0/24\n"},
		{"id,serial,ip\nS1,u1,10.1.3.7\nS2,u2,10.9.9.1\nS3,u3,10.9.9.9\nS4,u4,10.1.3.200\n", "rack,net\nrk1,10.1.2.0/24\nrk2,10.1.3.0/24\nrk3,10.9.9.0/24\n"},
	}
	series := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, dvfLinkSource, dvfLinkMapping))
	vs := pgingestrig.FlwServerOf(series, t, "server-a", nil)
	for n, st := range steps {
		flwWhole(vs, t, pgingestrig.PgiTexts{"ds_srv": st[0], "ds_rack": st[1]}, pgingestrig.RdfT0.Add(time.Duration(n)*13*time.Hour))
	}
	once := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, dvfLinkSource, dvfLinkMapping))
	vo := pgingestrig.FlwServerOf(once, t, "server-b", nil)
	last := steps[len(steps)-1]
	flwWhole(vo, t, pgingestrig.PgiTexts{"ds_srv": last[0], "ds_rack": last[1]}, pgingestrig.RdfT0)
	sl := func(s *pgingestrig.RdfSetup) string {
		return s.E.Text(t, fmt.Sprintf(`SELECT COALESCE(string_agg(l.ref, ' ' ORDER BY l.ref COLLATE "C"), '') FROM "s_%d".link l`, s.Ref.KGNo))
	}
	if a, b := sl(series), sl(once); a != b {
		t.Fatalf("the links of the series are %q and the links of one run %q", a, b)
	}
	if n := series.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".link`, series.Ref.KGNo)); n != 4 {
		t.Fatalf("%d links, S1 to rk2, S2 to rk3, S3 to rk3 and S4 to rk2 are expected", n)
	}
}
