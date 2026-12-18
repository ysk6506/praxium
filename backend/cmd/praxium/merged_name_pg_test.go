package main

import (
	"fmt"
	"testing"
)

// The values of a merged object are decided by the one order of the sources (ADR-0148, ADR-0242 decision 4), and the name it shows is the winning value of its name, whichever of the
// two objects the person chose to stay (ADR-0264): the merge shows what a reading of the sources again shows, so the same sources and the same decision give the same object after the
// merge and after every run, whichever source is read first. Every helper starts with mnm. The data is made up.

// mnmShown is the name the object of the id shows in the list of servers, and the values the object holds as one line.
func (s *splServer) mnmShown(t *testing.T, id string) string {
	t.Helper()
	shown := ""
	for name, i := range s.splServers(t) {
		if i == id {
			shown = name
		}
	}
	o := s.splGet(t, id)
	return fmt.Sprintf("shown=%s name=%s hostname=%s address=%s from=%s", shown, o.attrs["name"], o.attrs["hostname"], o.attrs["primary_address"], o.refs["name"])
}

// [REQ-1994]
func TestMnmTheNameOfAMergedServerIsTheSameAfterTheMergeAndAfterEveryRun(t *testing.T) {
	for _, side := range []string{"first", "second"} {
		t.Run("the survivor is the "+side+" source's server", func(t *testing.T) {
			s := splUp(t, false)
			s.a.set("/servers", splServerA("srvA1", "SN-1", "192.0.2.10"))
			s.b.set("/servers", splServerB("srvB1", "uuid-1", "192.0.2.10", "h1.example.test"))
			s.splRun(t, "src_a")
			s.splRun(t, "src_b")
			ids := s.splServers(t)
			survivor := ids["srvA1"]
			if side == "second" {
				survivor = ids["srvB1"]
			}
			s.splDecide(t, s.splCandidate(t, ids["srvA1"], ids["srvB1"]), "same", survivor)
			s.splApplied(t, "merge", 1)
			// the two sources have one rank, so the one whose id is first wins the name: srvA1, whichever server stays
			want := "shown=srvA1 name=srvA1 hostname=h1.example.test address=192.0.2.10 from=src_a/ds_servers/srvA1"
			if got := s.mnmShown(t, survivor); got != want {
				t.Fatalf("after the merge: %s, want %s", got, want)
			}
			for i, order := range [][]string{{"src_a", "src_b"}, {"src_b", "src_a"}, {"src_a", "src_b"}} {
				for _, source := range order {
					s.splRunClean(t, source, "source_conflict")
					if got := s.mnmShown(t, survivor); got != want {
						t.Fatalf("after the run %d of %s: %s, want %s", i, source, got, want)
					}
				}
			}
		})
	}
}
