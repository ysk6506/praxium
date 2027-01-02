package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// splKeyChangedWhileMerged is two servers of one source merged into one, with the source changing a key of the absorbed one while they are one thing.
func splKeyChangedWhileMerged(t *testing.T) (s *splServer, idS, idR, third string) {
	t.Helper()
	s = splUpTwoKeys(t)
	s.a.set("/servers", splServerA("a-9", "SN-9", "192.0.2.99"))
	s.b.set("/servers", splServerB2("b-1", "", "RF-1", "192.0.2.10", "h1.example.test", "SNB-1"), splServerB2("b-2", "uuid-2", "", "192.0.2.10", "h2.example.test", ""))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idS, idR, third = ids["b-2"], ids["b-1"], ids["a-9"]
	s.splDecide(t, s.splCandidate(t, idS, idR), "same", idS)
	s.splApplied(t, "merge", 1)
	s.b.set("/servers", splServerB2("b-1", "", "RF-1b", "192.0.2.10", "h1.example.test", "SNB-1"), splServerB2("b-2", "uuid-2", "", "192.0.2.10", "h2.example.test", ""))
	s.splRunClean(t, "src_b", "source_conflict")
	return s, idS, idR, third
}

// splEachHasItsOwn reads both sources again and holds that each of the two objects has the values and the key of its own record, and nothing of the other.
func (s *splServer) splEachHasItsOwn(t *testing.T, what, idS, idR string) {
	t.Helper()
	s.splRunClean(t, "src_b")
	s.splRunClean(t, "src_a")
	s.splIs(t, what, idR, "src_b", "name=b-1", "hostname=h1.example.test", "serial_number=SNB-1", "system_uuid=")
	s.splIs(t, what, idS, "src_b", "name=b-2", "hostname=h2.example.test", "system_uuid=uuid-2", "serial_number=")
	if got := s.splServers(t); len(got) != 3 || got["b-1"] != idR || got["b-2"] != idS {
		t.Errorf("%s: the servers: %v", what, got)
	}
	if other := strings.Join(s.splGet(t, idS).idents, " "); strings.Contains(other, "RF-1") {
		t.Errorf("%s: a key of the record b-1 is on the other object: %s", what, other)
	}
}

// [REQ-1934]
// A source changes a key of a record while its object is merged into another, and the two sides are records of one source. The records of a decision follow it whatever their
// keys are (ADR-0266): the revert is applied at once, each record goes back to its own object with the key it gives now, and no key line is asked of anybody. A revert that
// gives key lines, as an earlier release took them, is refused and changes nothing.
func TestSplAKeyLineThatCannotBeToldIsGivenToASideByTheDecision(t *testing.T) {
	s, idS, idR, third := splKeyChangedWhileMerged(t)
	for what, keeps := range map[string]string{"a side": idR, "a third object": third} {
		a := s.splRevertWith(t, idR, fmt.Sprintf(`[{"line":"kl-0000000000000000","keeps":%q}]`, keeps))
		if a.status != http.StatusUnprocessableEntity || !strings.Contains(a.text, "key_assignments") {
			t.Errorf("a key line given to %s: %d %s", what, a.status, a.text)
		}
	}
	if got := splKinds(s.splEvents(t)); strings.Contains(got, "split") {
		t.Fatalf("a split was made by a request that was refused: %s", got)
	}
	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	s.splEachHasItsOwn(t, "split", idS, idR)
}

// [REQ-1934]
// A split is corrected over REST by deciding again, with nothing changed in the source: the two are decided to be the same, merged, and the merge is taken back, split. Each
// record is under its own object with its own values however its keys changed in between, so there is no key line that can be given wrongly.
func TestSplAWrongKeyAssignmentIsCorrectedByMergingAndSplittingAgainWithNothingChangedInTheSource(t *testing.T) {
	s, idS, idR, _ := splKeyChangedWhileMerged(t)
	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	s.splEachHasItsOwn(t, "split", idS, idR)
	s.splDecide(t, s.splCandidate(t, idS, idR), "same", idS)
	s.splApplied(t, "merge", 2)
	s.splIsMerged(t, "merged again", idR, idS)
	s.splRevert(t, idR) // a merged pair is split by taking its merge back: there are no two objects to decide about
	s.splApplied(t, "split", 2)
	s.splEachHasItsOwn(t, "split again", idS, idR)
}
