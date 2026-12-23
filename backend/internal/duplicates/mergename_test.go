package duplicates_test

import (
	"testing"
)

// The name a merged object shows is the one its name value gives, whichever of the two objects stays (ADR-0264): a reading of the sources again names an object from the value of
// its name that wins, so a merge that kept the name of the survivor whatever the winning value said would show one name until the next run and another after it.
//
// [REQ-1994]
func TestTheNameOfAMergedObjectIsTheWinningValueOfItsNameWhicheverObjectStays(t *testing.T) {
	for _, side := range []string{"first", "second"} {
		t.Run("the survivor is the "+side, func(t *testing.T) {
			w := newWorld(t)
			name := w.attrNo("pr.common.name")
			a, b := w.bySerial("SN-1", "192.0.2.10"), w.byName("srvB1.example.test", "192.0.2.11")
			a.Name, b.Name = "srvA1", "srvB1"
			a.Attrs[name], b.Attrs[name] = w.str("srvA1"), w.str("srvB1")
			for no, at := range a.Attrs {
				at.SourceRef = "src-a/inv/1"
				a.Attrs[no] = at
			}
			for no, at := range b.Attrs {
				at.SourceRef = "src-b/cmdb/9"
				b.Attrs[no] = at
			}
			w.apply(a, b)
			idA, idB := mustObject(t, w, a), mustObject(t, w, b)
			survivor, absorbed := idA, idB
			if side == "second" {
				survivor, absorbed = idB, idA
			}
			plan, err := w.planner().Plan(w.ctx, survivor, absorbed)
			if err != nil || plan.Done || plan.TooLarge {
				t.Fatalf("plan: %+v %v", plan, err)
			}
			if got := plan.Batch.Objects[0].Name; got != "srvA1" {
				t.Errorf("the merged object shows %q, want srvA1: the name value of the first source wins, and the object shows it", got)
			}
			if got := plan.Batch.Objects[0].Attrs[name].Value; got != "srvA1" {
				t.Errorf("the name value is %v, want srvA1", got)
			}
		})
	}
}
