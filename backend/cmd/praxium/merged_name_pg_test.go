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

// Two objects made of records of one source (the processors of the first socket that one source gives by two keys) become one when a decision merges their servers
// (ADR-0265), whichever of the two servers stays, and the name they show is the same, and a run that reads the source again leaves it as it is: a merge asks for the values by
// the rule a run uses (ADR-0264).
//
// [REQ-1995]
func TestMnmTwoObjectsOfOneSourceKeepTheSameValueWhicheverStaysAndAfterARun(t *testing.T) {
	var shown []string
	for _, stays := range []string{"a-1", "b-1"} {
		s := mprUp(t, mprKeyClash)
		s.c.set("/cpus", `{"cpu_id":"c-1","mfr":"Acme","serial":"SN-1","socket":"0","vendor":"Acme"}`)
		s.c.set("/cpus_u", `{"cpu_id":"u-1","uuid":"uuid-1","socket":"0"}`)
		s.splRun(t, "src_a")
		s.splRun(t, "src_b")
		ids := s.splServers(t)
		s.splRunClean(t, "src_c")
		s.splDecide(t, s.splCandidate(t, ids["a-1"], ids["b-1"]), "same", ids[stays])
		s.splApplied(t, "merge", 1)
		s.splAppliedOf(t, "Cpu", "merge", 1)
		left := s.splList(t, "Cpu")
		if len(left) != 1 {
			t.Fatalf("the processors that are left: %v", left)
		}
		var id, after string
		for _, v := range left {
			id = v
			after = s.splGet(t, id).attrs["name"]
		}
		// the two records say two names for one processor, which the run tells
		s.splRunClean(t, "src_c", "source_conflict")
		if again := s.splGet(t, id).attrs["name"]; again != after {
			t.Errorf("the server %s stays: the name of the processor after the merge is %q and after a run %q", stays, after, again)
		}
		shown = append(shown, after)
	}
	if shown[0] != shown[1] {
		t.Errorf("the name of the merged processor is %q when the first server stays and %q when the second does", shown[0], shown[1])
	}
}
