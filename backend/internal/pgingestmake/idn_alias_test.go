package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
)

// [REQ-881] [REQ-882] [REQ-642] [REQ-641]
func TestIdnTheKeysOfARecordFindNoObjectOneObjectOrSeveralAndTheGroupsAreMadeWhateverTheOrder(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
	first := []string{"A,sn1,Zorvane,u1", "B,sn2,Zorvane,u2"}
	l1, _ := pgingestrig.IdnPipeline(s, t, pgingestrig.IdnServers(first...), pgingestrig.RdfT0, 0)
	a1 := pgingestrig.IdnBounds(s, t)
	if len(a1) != 2 || idnRefOf(a1, "ds_s", "A") == idnRefOf(a1, "ds_s", "B") {
		t.Fatalf("%+v", a1)
	}
	refA, refB := idnRefOf(a1, "ds_s", "A"), idnRefOf(a1, "ds_s", "B")
	pgingestrig.IdnApply(s, t)
	s.RdfSettle(t, l1)
	second := append(append([]string{}, first...),
		"C,sn1,Zorvane,u3",  // the serial finds A; the uuid is new and is bound to A
		"D,snD,Zorvane,u2",  // the uuid finds B; the serial is new and is bound to B
		"E,sn1,Zorvane,u2",  // the serial finds A and the uuid finds B: the first key wins, and it is told
		"F,snN,Zorvane,uN",  // three records that share keys one after another are one new object
		"G,snN,Zorvane,uM",  //
		"H,snM,Zorvane,uM",  //
		"L1,snL,Zorvane,u1", // a new serial that leads to A and to B is bound to neither
		"L2,snL,Zorvane,u2")
	for run, order := range [][]string{second, idnReversed(second), idnRotated(second, 3)} {
		l, counts := idnPipelineAfter(s, t, pgingestrig.IdnServers(order...), run)
		bs := pgingestrig.IdnBounds(s, t)
		want := map[string]string{"C": refA, "D": refB, "E": refA, "L1": refA, "L2": refB}
		for key, ref := range want {
			if got := idnRefOf(bs, "ds_s", key); got != ref {
				t.Errorf("run %d: %s is %s, want %s", run, key, got, ref)
			}
		}
		fgh := idnRefOf(bs, "ds_s", "F")
		if fgh == "" || fgh == refA || fgh == refB || idnRefOf(bs, "ds_s", "G") != fgh || idnRefOf(bs, "ds_s", "H") != fgh {
			t.Errorf("run %d: F, G and H are %s %s %s", run, fgh, idnRefOf(bs, "ds_s", "G"), idnRefOf(bs, "ds_s", "H"))
		}
		if counts.Dropped != 1 || counts.NewObjects != 1 {
			t.Errorf("run %d: %+v", run, counts)
		}
		if n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_problem p JOIN "s_%d".calc_record c ON c.rid = p.rid WHERE p.kind = 'identity_conflict' AND c.key = 'E'`, s.Ref.KGNo, s.Ref.KGNo)); n != 1 {
			t.Errorf("run %d: the conflict of E is told %d times", run, n)
		}
		idnUndo(s, t, l)
	}
}

func idnReversed(rows []string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[len(rows)-1-i] = r
	}
	return out
}

func idnRotated(rows []string, n int) []string {
	return append(append([]string{}, rows[n:]...), rows[:n]...)
}
