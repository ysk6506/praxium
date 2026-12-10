package pgingestmake

import (
	"encoding/json"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"strings"
	"testing"
)

// [REQ-942]
func TestRcpAVolatileValueIsStagedAsAnEntryAndLeftOutOfTheDocument(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.RcpVolatileMapping(t)))
	l, _ := pgingestrig.IdnPipeline(s, t, pgingestrig.PgiTexts{"ds_places": pgingestrig.PgiPlaces, "ds_servers": pgingestrig.PgiServers, "ds_vms": pgingestrig.PgiVMs}, pgingestrig.RdfT0, 0)
	pgingestrig.RcpExpand(s, t, l, true)
	counts := pgingestrig.RcpDo(s, t, l, 0, 0)
	got := rcpStaged(s, t)
	if counts.Volatile != 2 {
		t.Fatalf("%+v", counts)
	}
	seen := 0
	for ref, o := range got {
		for _, v := range o.Volatile {
			seen++
			attr, entry, _ := strings.Cut(v, "=")
			var doc map[string]map[string]any
			if err := json.Unmarshal([]byte(o.Doc), &doc); err != nil {
				t.Fatal(err)
			}
			if _, in := doc[attr]; in {
				t.Errorf("%s: the volatile attribute %s is in the document too", ref, attr)
			}
			var e map[string]any
			if err := json.Unmarshal([]byte(entry), &e); err != nil {
				t.Fatal(err)
			}
			if e["t"] != pgingestrig.RcpSeen || e["b"] != "observed" || (e["v"] != "on" && e["v"] != "off") || !strings.HasPrefix(fmt.Sprint(e["r"]), "src_pgi/ds_servers/") {
				t.Errorf("%s: the entry is %s", ref, entry)
			}
		}
	}
	if seen != 2 {
		t.Errorf("%d volatile values were found in the staged objects", seen)
	}
}

// [REQ-943] [REQ-643]
func TestRcpACellAFeedThatMakesNoObjectCannotReadIsAProblemOfTheRecordAndTheValueIsLeftOut(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.RcpVolatileMapping(t)))
	servers := "asset_id,serial,manufacturer,rack_tag,power_state\nSV1,sn1,Zorvane,RK1,maybe\nSV2,sn2,Zorvane,RK2,off\n"
	l, _ := pgingestrig.IdnPipeline(s, t, pgingestrig.PgiTexts{"ds_places": pgingestrig.PgiPlaces, "ds_servers": servers, "ds_vms": pgingestrig.PgiVMs}, pgingestrig.RdfT0, 0)
	pgingestrig.RcpExpand(s, t, l, true)
	pgingestrig.RcpDo(s, t, l, 0, 0)
	var found []string
	for _, p := range rcpProblems(s, t) {
		if strings.Contains(p, "invalid_value") {
			found = append(found, p)
		}
	}
	if len(found) != 1 || !strings.HasPrefix(found[0], "ds_servers/SV1/") || !strings.HasSuffix(found[0], "/invalid_value/power_state") {
		t.Errorf("the problems of the cells are %v", found)
	}
	volatile := 0
	for _, o := range rcpStaged(s, t) {
		volatile += len(o.Volatile)
	}
	if volatile != 1 {
		t.Errorf("%d volatile values: the one that was wrong is left out and the other is kept", volatile)
	}
}

// [REQ-933]
func TestRcpTwoRecordsOfOneObjectThatSayDifferentThingsHaveOneValueAndTheLosingOneIsAProblem(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, idnMoreSource, idnMoreMapping))
	a := "asset_id,serial,manufacturer,uuid,mac\nA,sn1,Zorvane,u1,aa:bb:cc:dd:ee:99\nA2,sn1,Zorvane,u1,aa:bb:cc:dd:ee:01\n"
	b := "asset_id,serial,manufacturer,uuid\n"
	l, _ := pgingestrig.IdnPipeline(s, t, pgingestrig.PgiTexts{"ds_a": a, "ds_b": b}, pgingestrig.RdfT0, 0)
	pgingestrig.RcpExpand(s, t, l, true)
	pgingestrig.RcpDo(s, t, l, 0, 0)
	got := rcpStaged(s, t)
	if len(got) != 1 {
		t.Fatalf("%d objects: %s", len(got), rcpText(got))
	}
	for _, o := range got {
		// the records were opened by the same run and are of the same source, feed and dataset: the natural key, smaller first
		if o.Name != "A" || strings.Join(o.Idents, ",") != "is.bmc_mac=aabbccddee99" {
			t.Errorf("the name and the identifier are not the ones of the record with the smaller key: %s", o.rcpText())
		}
		if !strings.Contains(o.SourceRefs, "src_idm/ds_a/A") || !strings.Contains(o.SourceRefs, "src_idm/ds_a/A2") {
			t.Errorf("the references are %s", o.SourceRefs)
		}
	}
	problems := rcpProblems(s, t)
	if len(problems) != 1 || problems[0] != fmt.Sprintf("ds_a/A2/0/%s/asset_id", pgschema.ProblemSourceConflict) {
		t.Errorf("the problems are %v", problems)
	}
}

// [REQ-932]
func TestRcpAnObjectThatNoRecordGivesANameKeepsTheNameTheRegistryHasAndOneThatARecordNamesTakesTheValue(t *testing.T) {
	const m = 2
	unnamed := strings.Replace(pgingestrig.IdnServerMapping, `"attributes":[{"attribute":"name","column":"asset_id"}],`, "", 1)
	if unnamed == pgingestrig.IdnServerMapping {
		t.Fatal("the mapping of the test was not made")
	}
	s, l := pgingestrig.RcpSharedWith(t, m, unnamed)
	pgingestrig.RcpDo(s, t, l, 0, 0)
	got := rcpStaged(s, t)
	for _, o := range got {
		if !strings.HasPrefix(o.Name, "n") || len(o.Name) != 2 {
			t.Errorf("the name is %q, not the one of the registry: %s", o.Name, o.rcpText())
		}
	}
	if len(got) != m+1 {
		t.Errorf("%d objects", len(got))
	}
	named, l2 := pgingestrig.RcpShared(t, m)
	pgingestrig.RcpDo(named, t, l2, 0, 0)
	for _, o := range rcpStaged(named, t) {
		if o.Name != "n1" && o.Name != "n2" && o.Name != "big" {
			t.Errorf("the name is %q, not the value of the cell the records give", o.Name)
		}
	}
}
