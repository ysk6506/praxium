package pgingest

import (
	"fmt"
	"slices"
	"testing"
)

const idnServerSource = `{"id":"src_idn","name":"idn","adapter":"file","datasets":[
 {"id":"ds_s","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"uuid"}]}]}`

const idnServerMapping = `{"feeds":[
 {"id":"f_s","dataset":"ds_s","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1},
              {"components":[{"property":"system_uuid","column":"uuid"}],"priority":2}]}]}`

func idnServers(rows ...string) pgiTexts {
	return pgiTexts{"ds_s": "asset_id,serial,manufacturer,uuid\n" + idnJoin(rows...)}
}

// [REQ-881] [REQ-882] [REQ-642] [REQ-641]
func TestIdnTheKeysOfARecordFindNoObjectOneObjectOrSeveralAndTheGroupsAreMadeWhateverTheOrder(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, idnServerSource, idnServerMapping))
	first := []string{"A,sn1,Zorvane,u1", "B,sn2,Zorvane,u2"}
	l1, _ := idnPipeline(s, t, idnServers(first...), rdfT0, 0)
	a1 := idnBounds(s, t)
	if len(a1) != 2 || idnRefOf(a1, "ds_s", "A") == idnRefOf(a1, "ds_s", "B") {
		t.Fatalf("%+v", a1)
	}
	refA, refB := idnRefOf(a1, "ds_s", "A"), idnRefOf(a1, "ds_s", "B")
	idnApply(s, t)
	s.rdfSettle(t, l1)
	second := append(append([]string{}, first...),
		"C,sn1,Zorvane,u3",  // the serial finds A; the uuid is new and is bound to A
		"D,snD,Zorvane,u2",  // the uuid finds B, but the serial is another one: D is another thing, and the uuid is not joined to it
		"E,sn1,Zorvane,u2",  // the serial finds A and the uuid finds B: the first key wins, and it is told
		"F,snN,Zorvane,uN",  // F and G have one serial and are one new object
		"G,snN,Zorvane,uM",  //
		"H,snM,Zorvane,uM",  // H has another serial: the uuid it shares with G joins them not
		"L1,snL,Zorvane,u1", // L1 and L2 have one serial that is neither A's nor B's: they are a new object
		"L2,snL,Zorvane,u2")
	for run, order := range [][]string{second, idnReversed(second), idnRotated(second, 3)} {
		l, counts := idnPipelineAfter(s, t, idnServers(order...), run)
		bs := idnBounds(s, t)
		want := map[string]string{"C": refA, "E": refA}
		for key, ref := range want {
			if got := idnRefOf(bs, "ds_s", key); got != ref {
				t.Errorf("run %d: %s is %s, want %s", run, key, got, ref)
			}
		}
		// two serial numbers are two things (ADR-0266 decision 2.4)
		fg, d, h, ll := idnRefOf(bs, "ds_s", "F"), idnRefOf(bs, "ds_s", "D"), idnRefOf(bs, "ds_s", "H"), idnRefOf(bs, "ds_s", "L1")
		if fg == "" || idnRefOf(bs, "ds_s", "G") != fg || idnRefOf(bs, "ds_s", "L2") != ll {
			t.Errorf("run %d: F and G are %s %s, L1 and L2 %s %s", run, fg, idnRefOf(bs, "ds_s", "G"), ll, idnRefOf(bs, "ds_s", "L2"))
		}
		apart := []string{refA, refB, fg, d, h, ll}
		slices.Sort(apart)
		if len(slices.Compact(apart)) != 6 || apart[0] == "" {
			t.Errorf("run %d: A, B, F, D, H and L1 are %v: want six objects", run, apart)
		}
		if counts.NewObjects != 4 {
			t.Errorf("run %d: %+v", run, counts)
		}
		if n := s.e.count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_problem p JOIN "s_%d".calc_record c ON c.rid = p.rid WHERE p.kind = 'identity_conflict' AND c.key = 'E'`, s.ref.KGNo, s.ref.KGNo)); n != 1 {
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
