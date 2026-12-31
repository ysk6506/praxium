package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// cvgSettled waits until the decisions have left a KG alone: nothing waits to be computed and no run of the KG was made for a while. It says false, with what the KG holds, when
// the KG does not get there.
func (c *cvgCase) cvgSettled(t *testing.T, kg string) bool {
	t.Helper()
	count := func(query string) int {
		var n int
		if err := c.s.db.QueryRow(query+` AND kg_id = (SELECT kg_id FROM kg_catalog WHERE name = $1)`, kg).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	runs, calm := -1, 0
	for i := 0; i < 200; i++ {
		if i%5 == 0 {
			c.s.splCall(t, http.MethodPost, "/v1/kgs/"+kg+"/duplicate-scans:rescan", splKeyOf("rescan"), `{"object_type":"PhysicalServer"}`)
		}
		time.Sleep(200 * time.Millisecond)
		now := count(`SELECT count(*) FROM sync_run WHERE true`)
		waiting := count(`SELECT count(*) FROM dup_merge WHERE ((state = 'merged' AND moves IS NULL) OR NOT COALESCE(recomputed, false))`) +
			count(`SELECT count(*) FROM dup_apply WHERE state = 'applying'`) + count(`SELECT count(*) FROM dup_result WHERE state = 'applying'`)
		if now == runs && waiting == 0 {
			calm++
		} else {
			calm = 0
		}
		if runs = now; calm >= 15 {
			return true
		}
	}
	t.Errorf("the KG %s does not settle: %d runs, the merges and splits still wait to be computed", kg, runs)
	return false
}

// cvgOneWay holds that no two standing merges of a KG say that each of two objects went into the other.
func (c *cvgCase) cvgOneWay(t *testing.T, kg string) {
	t.Helper()
	var n int
	if err := c.s.db.QueryRow(`SELECT count(*) FROM dup_merge a JOIN dup_merge b ON b.kg_id = a.kg_id AND b.survivor = a.absorbed AND b.absorbed = a.survivor AND b.state = 'merged'
		WHERE a.state = 'merged' AND a.kg_id = (SELECT kg_id FROM kg_catalog WHERE name = $1)`, kg).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n > 0 {
		t.Errorf("the KG %s says of %d pairs that each went into the other", kg, n)
	}
}

// [REQ-2030]
func TestCvgAKGFirstReadUnderChainedDecisionsTakesTheFirstOfThemBack(t *testing.T) {
	c := cvgWorld(t)
	orders := [][]string{{"src_a", "src_b", "src_c"}, {"src_b", "src_a", "src_c"}, {"src_a", "src_c", "src_b"}}
	kgs, read := map[string][]string{}, []string{}
	build := func(order []string) {
		name := c.buildIn(t, order...)
		kgs[name], read = order, append(read, name)
	}
	first := c.cvgMerge(t, "a-1", "b-1")
	build(orders[0]) // read under the first decision only, so the second moves an object in it
	c.cvgMerge(t, "b-3", "a-1")
	for _, order := range orders {
		build(order) // read under both, from nothing
	}
	for _, kg := range read {
		if !c.cvgSettled(t, kg) {
			return
		}
	}
	c.s.splRevert(t, first)
	c.note("b-1 is split off")
	for _, kg := range append([]string{"main"}, read...) {
		if !c.cvgSettled(t, kg) {
			return
		}
		c.cvgOneWay(t, kg)
	}
	for _, kg := range read {
		ref := c.buildIn(t, kgs[kg]...)
		if !c.cvgSettled(t, ref) {
			return
		}
		if diff := cvgDiff(c.s.cvgDump(t, c.rd, kg), c.s.cvgDump(t, c.rd, ref)); len(diff) > 0 {
			t.Errorf("the KG %s, read in the order %s, is not the one built from nothing:\n  %s", kg, strings.Join(kgs[kg], " "), strings.Join(diff, "\n  "))
		}
	}
}
