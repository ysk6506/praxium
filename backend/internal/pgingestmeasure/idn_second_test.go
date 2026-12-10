package pgingestmeasure

import (
	"flag"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"sort"
	"strconv"
	"testing"
	"time"
)

var idnGroup = flag.Int("idn.group", 300, "records of the group of several objects the measurement identifies")

// idnConflict is m servers that each have their own serial and uuid and, in the second run, all take the uuid of a placeholder: one
// group of m records, each bound to another object. It gives what the units of the second run read and the time of the run.
func idnConflict(t *testing.T, m int, explain bool) (map[string]*pgingestrig.IdnRead, time.Duration, ingest.IdentifyCounts) {
	t.Helper()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
	var first, second []string
	for i := 0; i < m; i++ {
		first = append(first, "A"+strconv.Itoa(i)+",sn"+strconv.Itoa(i)+",Zorvane,u"+strconv.Itoa(i))
		second = append(second, "A"+strconv.Itoa(i)+",sn"+strconv.Itoa(i)+",Zorvane,PH")
	}
	l1, _ := pgingestrig.IdnPipelineWith(s, t, pgingestrig.IdnServers(first...), pgingestrig.RdfT0, pgingestrig.IdnLimits{PageRows: 1000, Size: 500, Turns: 0, Rounds: 0, Settle: 0})
	pgingestrig.IdnApply(s, t)
	s.RdfSettle(t, l1)
	s.E.Exec(t, `VACUUM ANALYZE`)
	plans := &pgingestrig.IdnPlans{Most: map[string]*pgingestrig.IdnRead{}}
	if explain {
		s.E.St.IdentSeen = plans.IdnHook
		defer func() { s.E.St.IdentSeen = nil }()
	}
	began := pgingestrig.IdnNow.Now()
	_, counts := pgingestrig.IdnPipelineWith(s, t, pgingestrig.IdnServers(second...), pgingestrig.RdfT0.Add(time.Hour), pgingestrig.IdnLimits{PageRows: 1000, Size: 500, Turns: 0, Rounds: 0, Settle: 0})
	return plans.Most, pgingestrig.IdnNow.Now().Sub(began), counts
}

// [REQ-883]
func TestIdnAGroupOfSeveralObjectsIsReadOnceForEachKeyAndWhatAUnitReadsOfItGrowsWithTheGroupAndNoFaster(t *testing.T) {
	small, _, counts := idnConflict(t, 300, true)
	large, _, _ := idnConflict(t, 900, true)
	if counts.Unresolved != 0 || len(small) < 5 {
		t.Fatalf("%d statements, %+v", len(small), counts)
	}
	var whats []string
	for what := range large {
		whats = append(whats, what)
	}
	sort.Strings(whats)
	for _, what := range whats {
		for table, n := range large[what].Rows {
			// a group is one unit and a unit reads each of its pairs and keys: three times the records are three times the rows (and a
			// little over), where a read of the pairs that have a key once for each pair would be nine times
			if before, ok := small[what]; ok && n > 3.5*before.Rows[table]+50 {
				t.Errorf("%s reads %v rows of %s for a group of 900 records and %v for one of 300", what, n, table, before.Rows[table])
			}
			if n > 40*900 {
				t.Errorf("%s reads %v rows of %s for a group of 900 records", what, n, table)
			}
		}
	}
}

// [REQ-883]
func TestIdnMeasureTheIdentificationOfAGroupOfManyObjects(t *testing.T) {
	_, took, counts := idnConflict(t, *idnGroup, false)
	if counts.Rounds == 0 {
		t.Errorf("the identification of a group of %d records made no round: %+v", *idnGroup, counts)
	}
	t.Logf("a group of %d records of %d objects: %v, %+v", *idnGroup, *idnGroup, took, counts)
}
