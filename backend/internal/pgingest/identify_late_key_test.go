package pgingest

import (
	"fmt"
	"strings"
	"testing"
)

// A rack of the KG is keyed by its tag alone. Then a record comes that gives the tag and a key through a room that the same run makes: the key through the room is ready
// rounds after the tag, when the rack has been given to the record that was there. The two records are one rack, as the computation of everything over the same rows says.
//
// [REQ-642]
func TestRqcARecordWhoseContextKeyIsReadyAfterTheObjectOfItsOtherKeyWasGivenJoinsIt(t *testing.T) {
	s, v := ctlNew(t)
	c := ctlCapture{}
	for ds := range ctlHeaders {
		c[ds] = nil
	}
	c["ds_racks"] = []string{"K4,,,,,rack a,T1"}
	ctlRun(v, t, c, 0)
	racks := func() string {
		return s.e.text(t, fmt.Sprintf(`SELECT count(*) || ' ' || COALESCE(string_agg(ref, ','), '') FROM "s_%d".object WHERE name LIKE 'rack %%' AND retired_seq IS NULL`, s.ref.KGNo))
	}
	first := racks()
	if !strings.HasPrefix(first, "1 ") {
		t.Fatalf("the record of the tag is the objects %q", first)
	}
	c["ds_sites"] = []string{"HQ"}
	c["ds_places"] = []string{"1,HQ,B1,F1,R1"}
	c["ds_racks"] = []string{"K1,HQ,B1,F1,R1,rack a,T1", "K4,,,,,rack a,T1"}
	ctlRun(v, t, c, 1)
	if got := racks(); got != first {
		t.Errorf("the racks are %q, and were %q before the record with the room came", got, first)
	}
	s.e.exec(t, `UPDATE source_state SET full_compute = true`)
	if rep := ctlRun(v, t, c, 2); rep.Diff.Rows != 0 || racks() != first {
		t.Errorf("the computation of everything changes %d rows and leaves the racks %q: %+v", rep.Diff.Rows, racks(), rep.Diff.Tally)
	}
}
