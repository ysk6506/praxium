package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"sort"
	"testing"
)

// idnChain is n records that share a key one after another: the record i has its serial in common with the record before it and its
// uuid with the one after it. The records are named so that the smallest names are at the ends and in the middle, which is where the
// smallest label of a group starts from.
func idnChain(prefix string, n, valley int) []string {
	rank := func(i int) int {
		switch i {
		case 0:
			return 0
		case valley:
			return 1
		}
		return 100 + i
	}
	rows := make([]string, n)
	for i := 0; i < n; i++ {
		rows[i] = fmt.Sprintf("%s%03d,%ssn%d,Zorvane,%su%d", prefix, rank(i), prefix, i/2, prefix, (i+1)/2)
	}
	return rows
}

// idnObjectsOf is how many records each object of the run has, by the objects' ids.
func idnObjectsOf(s *pgingestrig.RdfSetup, t *testing.T) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, b := range pgingestrig.IdnBounds(s, t) {
		out[b.Ref] = append(out[b.Ref], b.Key)
	}
	for _, keys := range out {
		sort.Strings(keys)
	}
	return out
}

// idnTurns is the most turns the search for the groups took in any round.
func idnTurns(s *pgingestrig.RdfSetup, t *testing.T) int {
	t.Helper()
	return s.E.Count(t, fmt.Sprintf(`SELECT coalesce(max(iter), 0) FROM "s_%d".calc_label`, s.Ref.KGNo))
}

// [REQ-882]
func TestIdnAChainOfRecordsLongerThanTheTurnsOfTheDefaultIsOneObjectAndTheTurnsItTakesGrowMoreSlowlyThanItsLength(t *testing.T) {
	turns := map[int]int{}
	for _, n := range []int{27, 110, 440} {
		s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
		_, counts := pgingestrig.IdnPipelineWith(s, t, pgingestrig.IdnServers(idnChain("r", n, n/2)...), pgingestrig.RdfT0, pgingestrig.IdnLimits{PageRows: 2, Size: 0, Turns: 0, Rounds: 0, Settle: 0})
		objs := idnObjectsOf(s, t)
		if len(objs) != 1 || counts.NewObjects != 1 || counts.Unsettled != 0 || counts.Unresolved != 0 {
			t.Fatalf("a chain of %d records is %d objects: %+v", n, len(objs), counts)
		}
		turns[n] = idnTurns(s, t)
	}
	t.Logf("turns by the length of the chain: %v", turns)
	// a chain is followed by jumps: four times the records are a few turns more, not four times the turns
	if turns[110] > 14 || turns[440] > turns[110]+4 {
		t.Errorf("the turns grow with the length of the chain: %v", turns)
	}
}

// [REQ-882]
func TestIdnARoundWhoseSearchIsStoppedByItsLimitBindsNoGroupThatIsNotWholeAndLeavesTheRecordsOfItUnresolvedAndCounted(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
	// a chain of 60 records, which two turns do not follow to its end (and Go is let hold one pair, so it does not end it either), and three records that share their keys, which they do
	rows := append(idnChain("c", 60, 30), "s1,snS1,Zorvane,uS1", "s2,snS1,Zorvane,uS2", "s3,snS3,Zorvane,uS2")
	_, counts := pgingestrig.IdnPipelineWith(s, t, pgingestrig.IdnServers(rows...), pgingestrig.RdfT0, pgingestrig.IdnLimits{PageRows: 2, Size: 0, Turns: 2, Rounds: 0, Settle: 1})
	objs := idnObjectsOf(s, t)
	if counts.Unsettled != 60 || counts.Unresolved != 60 || counts.NewObjects != 1 || len(objs) != 1 {
		t.Fatalf("%+v, %d objects: %v", counts, len(objs), objs)
	}
	for _, keys := range objs {
		if fmt.Sprint(keys) != "[s1 s2 s3]" {
			t.Errorf("the only object is of %v", keys)
		}
	}
	// no record of the chain is in an object, and none of the pairs is bound to a group that was a piece
	for _, b := range pgingestrig.IdnBounds(s, t) {
		if b.Key[0] == 'c' {
			t.Errorf("%+v", b)
		}
	}
	if n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_problem WHERE kind = 'identity_conflict'`, s.Ref.KGNo)); n != 0 {
		t.Errorf("%d problems of conflict: the records were left, no record conflicts", n)
	}
}

// [REQ-882]
func TestIdnTheSameChainWithTheLimitOfTheTurnsRaisedIsOneObjectAndMakesTheSameObjectInAnyOrderOfTheRows(t *testing.T) {
	var want string
	for n, order := range []func([]string) []string{func(r []string) []string { return r }, idnReversed, func(r []string) []string { return idnRotated(r, 17) }} {
		s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
		_, counts := pgingestrig.IdnPipelineWith(s, t, pgingestrig.IdnServers(order(idnChain("c", 60, 30))...), pgingestrig.RdfT0, pgingestrig.IdnLimits{PageRows: 2 + n, Size: 7, Turns: 0, Rounds: 0, Settle: 0})
		if counts.NewObjects != 1 || counts.Unsettled != 0 {
			t.Fatalf("%+v", counts)
		}
		got := idnState(s, t)
		for ref := range idnObjectsOf(s, t) {
			got += ref
		}
		if n == 0 {
			want = got
		} else if got != want {
			t.Errorf("order %d makes\n%s\nand the first order\n%s", n, got, want)
		}
	}
}
