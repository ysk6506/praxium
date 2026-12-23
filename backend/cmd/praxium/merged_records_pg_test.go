package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The records that stood under an object when a merge absorbed it stand under the survivor (ADR-0264 decision 9): a run that reads one source after the merge makes the values of
// the survivor from every record of it, the ones of the other source that it did not read again too. Every helper starts with mrb. The data is made up.

// mrbValues is what the object of the id holds, as one line.
func (s *splServer) mrbValues(t *testing.T, id string) string {
	t.Helper()
	o := s.splGet(t, id)
	shown := ""
	for name, i := range s.splServers(t) {
		if i == id {
			shown = name
		}
	}
	return fmt.Sprintf("shown=%s name=%s manufacturer=%s serial=%s uuid=%s host=%s address=%s", shown, o.attrs["name"], o.attrs["manufacturer"], o.attrs["serial_number"], o.attrs["system_uuid"], o.attrs["hostname"], o.attrs["primary_address"])
}

// mrbMerged is a server where src_a gives srvA1 (maker, serial) and src_b gives a server of a uuid and a host name, with one address, merged by a decision with the survivor
// given: "a" or "b".
func mrbMerged(t *testing.T, stays string) (s *splServer, id string) {
	t.Helper()
	s = splUp(t, false)
	s.a.set("/servers", splServerA("srvA1", "SNA-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("srvB1", "uuid-b1", "192.0.2.10", "gpu-b1.example.test"))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	id = ids["srvA1"]
	if stays == "b" {
		id = ids["srvB1"]
	}
	s.splDecide(t, s.splCandidate(t, ids["srvA1"], ids["srvB1"]), "same", id)
	s.splApplied(t, "merge", 1)
	return s, id
}

// [REQ-1996]
func TestMrbARunOfOneSourceKeepsWhatTheOtherSourceGaveToAMergedObject(t *testing.T) {
	for _, stays := range []string{"a", "b"} {
		t.Run("the survivor is the server of the source "+stays, func(t *testing.T) {
			s, id := mrbMerged(t, stays)
			// the first source comes first in the order of the sources: its name stays, the single values of each stay
			steps := []struct {
				what string
				do   func()
				run  string
				want string
			}{
				{"just after the merge", func() {}, "", "shown=srvA1 name=srvA1 manufacturer=Acme serial=SNA-1 uuid=uuid-b1 host=gpu-b1.example.test address=192.0.2.10"},
				{"the second source changes a value that is no name", func() { s.b.set("/servers", splServerB("srvB1", "uuid-b1", "192.0.2.10", "gpu-b1x.example.test")) }, "src_b",
					"shown=srvA1 name=srvA1 manufacturer=Acme serial=SNA-1 uuid=uuid-b1 host=gpu-b1x.example.test address=192.0.2.10"},
				{"the first source changes a value that is no name", func() { s.a.set("/servers", splServerA("srvA1", "SNA-1", "192.0.2.11")) }, "src_a",
					"shown=srvA1 name=srvA1 manufacturer=Acme serial=SNA-1 uuid=uuid-b1 host=gpu-b1x.example.test address=192.0.2.11"},
				{"the second source changes the column its name comes from", func() { s.b.set("/servers", splServerB("srvB2", "uuid-b1", "192.0.2.10", "gpu-b1x.example.test")) }, "src_b",
					"shown=srvA1 name=srvA1 manufacturer=Acme serial=SNA-1 uuid=uuid-b1 host=gpu-b1x.example.test address=192.0.2.11"},
				{"the first source changes the column its name comes from", func() { s.a.set("/servers", splServerA("srvA2", "SNA-1", "192.0.2.11")) }, "src_a",
					"shown=srvA2 name=srvA2 manufacturer=Acme serial=SNA-1 uuid=uuid-b1 host=gpu-b1x.example.test address=192.0.2.11"},
			}
			for _, st := range steps {
				st.do()
				if st.run != "" {
					s.splRunClean(t, st.run, "source_conflict")
				}
				if got := s.mrbValues(t, id); got != st.want {
					t.Fatalf("%s: the merged server holds\n  %s\nwant\n  %s", st.what, got, st.want)
				}
			}
		})
	}
}

// mrbCore is what a merged server holds of the values that do not depend on which record is read last, as one line.
func (s *splServer) mrbCore(t *testing.T, id string) string {
	t.Helper()
	o := s.splGet(t, id)
	return fmt.Sprintf("name=%s manufacturer=%s serial=%s", o.attrs["name"], o.attrs["manufacturer"], o.attrs["serial_number"])
}

// A chain of merges: a server absorbs a second and is itself merged into a third. A run of the second source only, after either of its two records changed, leaves the name, the
// maker and the serial number that the first source gave, and the first source's run changes its own value only.
//
// [REQ-1996]
func TestMrbAChainOfMergesKeepsEveryRecordThroughARunOfOneSource(t *testing.T) {
	s := splUp(t, false)
	s.a.set("/servers", splServerA("srvA1", "SNA-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("srvB1", "uuid-b1", "192.0.2.10", "gpu-b1.example.test"), splServerB("srvB2", "uuid-b2", "192.0.2.10", "gpu-b2.example.test"))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idS, idB, idC := ids["srvA1"], ids["srvB1"], ids["srvB2"]
	s.splDecide(t, s.splCandidate(t, idS, idC), "same", idS) // the third goes into the first
	s.splApplied(t, "merge", 1)
	s.splDecide(t, s.splCandidate(t, idS, idB), "same", idB) // the first goes into the second
	s.splApplied(t, "merge", 2)

	want := s.mrbCore(t, idB)
	if want != "name=srvA1 manufacturer=Acme serial=SNA-1" {
		t.Fatalf("just after the two merges the server holds %s", want)
	}
	s.b.set("/servers", splServerB("srvB1", "uuid-b1", "192.0.2.10", "gpu-b1.example.test"), splServerB("srvB2", "uuid-b2", "192.0.2.10", "gpu-b2x.example.test"))
	s.splRunClean(t, "src_b", "source_conflict")
	if got := s.mrbCore(t, idB); got != want {
		t.Errorf("a run of the second source after its record of the first merge changed: the server holds %s, wanted %s", got, want)
	}
	s.b.set("/servers", splServerB("srvB1", "uuid-b1", "192.0.2.10", "gpu-b1y.example.test"), splServerB("srvB2", "uuid-b2", "192.0.2.10", "gpu-b2x.example.test"))
	s.splRunClean(t, "src_b", "source_conflict")
	if got := s.mrbCore(t, idB); got != want {
		t.Errorf("a run of the second source after its record of the second merge changed: the server holds %s, wanted %s", got, want)
	}
	s.a.set("/servers", splServerA("srvA1", "SNA-1", "192.0.2.12"))
	s.splRunClean(t, "src_a", "source_conflict")
	if got := s.mrbCore(t, idB); got != want {
		t.Errorf("a run of the first source: the server holds %s, wanted %s", got, want)
	}
	if o := s.splGet(t, idB); o.attrs["primary_address"] != "192.0.2.12" {
		t.Errorf("the address the first source reads now: %v", o.attrs["primary_address"])
	}
}

// The merge is split after a run of one source, and each source is read alone afterwards: each object holds the values of its own records at the split and after each run, the
// object of the first source keeps the maker and the serial number that only its source gave.
//
// [REQ-1996]
func TestMrbASplitAfterARunOfOneSourceGivesEachObjectItsOwnValues(t *testing.T) {
	s, idS := mrbMerged(t, "a")
	idR := s.mrbAbsorbed(t, idS)
	s.b.set("/servers", splServerB("srvB1", "uuid-b1", "192.0.2.10", "gpu-b1x.example.test"))
	s.splRunClean(t, "src_b", "source_conflict")
	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	s.splIs(t, "the split", idS, "src_a", "name=srvA1", "manufacturer=Acme", "serial_number=SNA-1", "hostname=", "system_uuid=")
	s.splIs(t, "the split", idR, "src_b", "name=srvB1", "manufacturer=", "hostname=gpu-b1x.example.test", "system_uuid=uuid-b1")

	s.a.set("/servers", splServerA("srvA1", "SNA-1", "192.0.2.11"))
	s.splRunClean(t, "src_a")
	s.splIs(t, "a run of the first source", idS, "src_a", "name=srvA1", "manufacturer=Acme", "serial_number=SNA-1", "primary_address=192.0.2.11", "hostname=")
	s.splIs(t, "a run of the first source", idR, "src_b", "name=srvB1", "manufacturer=", "hostname=gpu-b1x.example.test")
	s.b.set("/servers", splServerB("srvB1", "uuid-b1", "192.0.2.10", "gpu-b1y.example.test"))
	s.splRunClean(t, "src_b")
	s.splIs(t, "a run of the second source", idR, "src_b", "name=srvB1", "manufacturer=", "hostname=gpu-b1y.example.test")
	s.splIs(t, "a run of the second source", idS, "src_a", "name=srvA1", "manufacturer=Acme", "serial_number=SNA-1", "primary_address=192.0.2.11")
}

// mrbAbsorbed is the id of the object that a merge with the survivor of the id absorbed.
func (s *splServer) mrbAbsorbed(t *testing.T, survivor string) string {
	t.Helper()
	var id string
	if err := s.db.QueryRow(`SELECT absorbed FROM dup_merge WHERE survivor = $1 AND state = 'merged'`, survivor).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// A merge of an earlier release has records that still stand under the absorbed object and no mark that the work was done. The server follows them to the survivor once, as it
// does the children of the parents it merged (ADR-0263), and a run of one source after that keeps what the other gave.
//
// [REQ-1996]
func TestMrbAMergeOfAnEarlierReleaseHasItsRecordsGivenToTheSurvivor(t *testing.T) {
	s, idB := mrbMerged(t, "b")
	idA := s.mrbAbsorbed(t, idB)
	rref, aNo := s.mrbAge(t, idA, idB)
	ask := func() {
		s.splCall(t, http.MethodPost, "/v1/kgs/main/duplicate-scans:rescan", splKeyOf("rescan"), `{"object_type":"PhysicalServer"}`)
	}
	splWait(t, "the records are given to the survivor", ask, func() bool {
		var done bool
		if err := s.db.QueryRow(`SELECT COALESCE(recomputed, false) FROM dup_merge WHERE absorbed = $1`, idA).Scan(&done); err != nil {
			t.Fatal(err)
		}
		return done
	})
	var left int
	if err := s.db.QueryRow(`SELECT count(*) FROM `+rref+` WHERE role IN (1, 4) AND target_no = $1`, aNo).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Errorf("%d references still name the absorbed object", left)
	}
	s.b.set("/servers", splServerB("srvB1", "uuid-b1", "192.0.2.10", "gpu-b1x.example.test"))
	s.splRunClean(t, "src_b", "source_conflict")
	want := "shown=srvA1 name=srvA1 manufacturer=Acme serial=SNA-1 uuid=uuid-b1 host=gpu-b1x.example.test address=192.0.2.10"
	if got := s.mrbValues(t, idB); got != want {
		t.Errorf("a run of the second source after the mend: the server holds\n  %s\nwant\n  %s", got, want)
	}
	if strings.Contains(s.mrbValues(t, idB), "<nil>") {
		t.Error("a value is nil")
	}
}

// A merge whose servers have children of a third source (ADR-0263) and whose records follow the survivor (this ADR) do not get in each other's way: a run of one source after the
// merge keeps what the other gave to the survivor, and the children, which that run reads again to make their links, stay on the survivor (ADR-0264 decision 10) and are no orphans,
// whichever source is read next.
//
// [REQ-1996] [REQ-1998]
func TestMrbTheChildrenOfAMergedServerAndTheRecordsOfItsSourcesStayOnTheSurvivor(t *testing.T) {
	s := mprUp(t, mprChildren)
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idA, idB := ids["a-1"], ids["b-1"]
	s.splRunClean(t, "src_c")
	s.splDecide(t, s.splCandidate(t, idA, idB), "same", idB)
	s.splApplied(t, "merge", 1)
	want := s.mrbCore(t, idB)
	if !strings.Contains(want, "name=a-1") || !strings.Contains(want, "serial=SN-1") {
		t.Fatalf("just after the merge the survivor holds %s", want)
	}
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h2.example.test"))
	s.splRunClean(t, "src_b", "source_conflict")
	if got := s.mrbCore(t, idB); got != want {
		t.Errorf("a run of the second source: the survivor holds %s, wanted %s", got, want)
	}
	s.mprHolds(t, "a run of the second source", 2, 2, map[string]string{"c-1": idB, "c-2": idB})
	s.splRunClean(t, "src_c")
	s.mprHolds(t, "a run of the third source", 2, 2, map[string]string{"c-1": idB, "c-2": idB})
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.14"))
	s.splRunClean(t, "src_a", "source_conflict")
	if got := s.mrbCore(t, idB); got != want {
		t.Errorf("a run of the first source: the survivor holds %s, wanted %s", got, want)
	}
	s.mprHolds(t, "a run of the first source", 2, 2, map[string]string{"c-1": idB, "c-2": idB})
}

// mrbAge puts the merge of the object a into the object b into the state an earlier release left: the records of the first source under the absorbed object, and no mark. It
// gives the table of the references and the number of the absorbed object.
func (s *splServer) mrbAge(t *testing.T, idA, idB string) (rref string, aNo int64) {
	t.Helper()
	rref, aNo = s.mrbAgeRecords(t, idA, idB)
	s.mrbUnmark(t, idA)
	return rref, aNo
}

// mrbUnmark takes away the mark that the work of the merge was done, so that the server does it.
func (s *splServer) mrbUnmark(t *testing.T, absorbed string) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE dup_merge SET recomputed = NULL WHERE absorbed = $1`, absorbed); err != nil {
		t.Fatal(err)
	}
}

// mrbAgeRecords puts only the records into that state: the server still takes the work for done and leaves them.
func (s *splServer) mrbAgeRecords(t *testing.T, idA, idB string) (rref string, aNo int64) {
	t.Helper()
	schema := s.mprSchema(t)
	rref = pgschema.Qualified(schema, pgschema.TableRecordRef)
	obj := pgschema.Qualified(schema, pgschema.TableObject)
	var bNo int64
	if err := s.db.QueryRow(`SELECT obj_no FROM `+obj+` WHERE ref = $1`, idA).Scan(&aNo); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT obj_no FROM `+obj+` WHERE ref = $1`, idB).Scan(&bNo); err != nil {
		t.Fatal(err)
	}
	res, err := s.db.Exec(`UPDATE `+rref+` SET target_no = $1 WHERE role IN (1, 4) AND target_no = $2 AND src_no = (SELECT src_no FROM source_state WHERE source_id = 'src_a')`, aNo, bNo)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		t.Fatal("the records of the first source did not stand under the survivor after the merge")
	}
	// an earlier release marked no record to be read again for a merge
	if _, err := s.db.Exec(`UPDATE `+rref+` SET state = $1 WHERE state = $2 AND target_no IN ($3, $4)`, pgschema.RefResolved, pgschema.RefUnresolved, aNo, bNo); err != nil {
		t.Fatal(err)
	}
	return rref, aNo
}
