package pgschema_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// expectedTables works out from the model alone how many tables a KG has: a table per type, a table of
// volatile values per type that has one beyond what every type has, and the fixed tables.
func expectedTables(t *testing.T, reg *model.Registry) (types, withState int) {
	t.Helper()
	all := reg.ObjectTypes()
	volatile := map[int]int{}
	per := make([]map[int]bool, len(all))
	for i, ot := range all {
		per[i] = map[int]bool{}
		for _, p := range reg.EffectiveProperties(ot.ID) {
			if p.EffectiveHistory() == model.HistoryVolatile {
				per[i][p.AttrNo] = true
				volatile[p.AttrNo]++
			}
		}
	}
	for i := range all {
		for no := range per[i] {
			if volatile[no] != len(all) {
				withState++
				break
			}
		}
	}
	return len(all), withState
}

// [REQ-560]
func TestTheStandardModelHasAPlan(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	search, err := pgschema.DefaultSearchSet(reg)
	if err != nil {
		t.Fatal(err)
	}
	opts := pgschema.Options{KGNo: 1, Search: search, WithStats: true}
	plan, err := pgschema.Build(reg, opts)
	if err != nil {
		t.Fatal(err)
	}
	types, withState := expectedTables(t, reg)
	if want := types + withState + len(pgschema.FixedTables()); len(plan.Tables()) != want {
		t.Fatalf("%d tables, want %d (%d types, %d with state)", len(plan.Tables()), want, types, withState)
	}
	counts := map[string]int{}
	for _, s := range plan.Steps {
		counts[s.What]++
		if len(s.Name) > pgschema.MaxIdentBytes {
			t.Errorf("the name %q is %d bytes", s.Name, len(s.Name))
		}
		if s.SQL == "" || s.Phase != pgschema.InTx {
			t.Errorf("step %s: empty text or not in the transaction", s.Name)
		}
	}
	if counts[pgschema.WhatIndex] < len(search) || counts[pgschema.WhatStatistics] == 0 {
		t.Errorf("indexes %d for %d searched, statistics %d", counts[pgschema.WhatIndex], len(search), counts[pgschema.WhatStatistics])
	}
	t.Logf("types %d, with state %d, tables %d, indexes %d (search %d), statistics %d, statements %d",
		types, withState, len(plan.Tables()), counts[pgschema.WhatIndex], len(search), counts[pgschema.WhatStatistics], len(plan.Steps))
	if len(plan.Manifest.CommonState) < 2 {
		t.Errorf("the standard model has a lifecycle and an operating state in every type: %v", plan.Manifest.CommonState)
	}
}

func TestTheStandardPlanIsTheSameTwiceAndItsManifestFollowsItself(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	search, _ := pgschema.DefaultSearchSet(reg)
	opts := pgschema.Options{KGNo: 3, Search: search, WithStats: true}
	a, err := pgschema.Build(reg, opts)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := pgschema.Build(reg, opts)
	var ta, tb strings.Builder
	for _, s := range a.Steps {
		ta.WriteString(s.SQL + ";\n")
	}
	for _, s := range b.Steps {
		tb.WriteString(s.SQL + ";\n")
	}
	if ta.String() != tb.String() {
		t.Fatal("two plans of the same input differ")
	}
	delta, err := pgschema.Diff(a.Manifest, b.Manifest)
	if err != nil || len(delta.Steps) != 0 {
		t.Fatalf("a manifest against itself: %v %v", delta.Steps, err)
	}
}

// [REQ-1709]
// The search set of the standard model holds the management address of every type the identity judge asks it of (and of its subtypes), and no host name or name: a
// sign that cannot make a candidate alone is not asked, so it gets no index (ADR-0242 decision 2).
func TestTheSearchSetHoldsTheSignsTheScanForDuplicatesAsks(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	set, err := pgschema.DefaultSearchSet(reg)
	if err != nil {
		t.Fatal(err)
	}
	const address, hostname = 29, 202 // pr.addressable.primary_address, the host name
	in := map[int]bool{}
	for _, e := range set {
		if e.AttrNo == address {
			in[e.TypeNo] = true
		}
	}
	server, _ := reg.ObjectTypeByName("PhysicalServer")
	firewall, _ := reg.ObjectTypeByName("Firewall")
	site, _ := reg.ObjectTypeByName("Site")
	if !in[server.TypeNo] || !in[firewall.TypeNo] || in[site.TypeNo] {
		t.Fatalf("the address is searched in server %v, firewall %v, site %v", in[server.TypeNo], in[firewall.TypeNo], in[site.TypeNo])
	}
	for _, e := range set {
		if e.AttrNo == hostname {
			t.Fatalf("the host name is in the search set of type %d", e.TypeNo)
		}
	}
}
