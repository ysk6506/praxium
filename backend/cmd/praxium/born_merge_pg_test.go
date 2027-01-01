package main

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The merge that a collection itself makes (ADR-0265): the identification joins the keys a decision of same names (ADR-0242 decision 3), and the join is kept as a merge,
// so that a decision of different takes it back. The data is made up. Every helper starts with brn.

// brnDecided makes two servers one by a decision that a server takes, stops that server and gives the rig: its data folder holds the decision, and the sources say what they
// said.
func brnDecided(t *testing.T) *splServer {
	t.Helper()
	s := splUp(t, false)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h1.example.test"))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	s.splDecide(t, s.splCandidate(t, ids["a-1"], ids["b-1"]), "same", ids["a-1"])
	s.splApplied(t, "merge", 1)
	s.stop()
	return s
}

// brnCollect reads both sources into the database with ingest run alone, with the definitions of the data folder of the server.
func brnCollect(t *testing.T, s *splServer, dsn string) {
	t.Helper()
	r := irpNew(t)
	dir := t.TempDir()
	for _, src := range []struct{ source, mapping, secret, token string }{
		{fmt.Sprintf(splSourceA, "http://"+s.a.hostPort()+"/v1"), impMapping("src_a", splFeedA), "sec_a", srkTok1},
		{fmt.Sprintf(splSourceB, "http://"+s.b.hostPort()+"/v1", ""), impMapping("src_b", fmt.Sprintf(splFeedB, "")), "sec_b", srkTok2},
	} {
		code, out, errOut := r.irpExec("ingest", "run", "-store-dsn-file", dsn, "-data-dir", s.r.e.dataDir, "-accept", "first_apply,definitions_changed",
			"-source", putFile(t, dir, src.secret+"-source.json", []byte(src.source)), "-mapping", putFile(t, dir, src.secret+"-mapping.json", []byte(src.mapping)),
			"-credential", src.secret+".token="+putFile(t, dir, src.secret, []byte(src.token)))
		if code != exitOK || !strings.Contains(out, "end=succeeded") {
			t.Fatalf("ingest run: %d %s\n%s", code, errOut, out)
		}
	}
}

// brnServe serves the database with the data folder of the rig.
func brnServe(t *testing.T, s *splServer, dsn, path string) {
	t.Helper()
	args := slices.Clone(s.args)
	args[slices.Index(args, "-store-dsn-file")+1] = path
	s.irwServer, s.clock = splServe(t, args...)
	s.args, s.dsn = args, dsn
	s.db = cvgSQL(t, dsn)
}

func cvgSQL(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// brnDecideDifferent changes the decision to different on the server the decision was made on, and stops it. What that server does about its own KG is not waited for: the
// change of the definitions is what the test takes to the other database.
func brnDecideDifferent(t *testing.T, s *splServer, absorbed string) {
	t.Helper()
	s.irwServer, s.clock = splServe(t, s.args...)
	s.splRevert(t, absorbed)
	s.stop()
}

// [REQ-2023] [REQ-2029]
// Two sources are read by ingest run alone into a new database while the definitions hold that their two servers are one: they are one server, with the merge kept. The
// decision is then changed to different, and there are two servers again, each with the values of its own records, as a collection under that decision makes them.
func TestBrnAJoinMadeByACollectionIsSplitByADecisionOfDifferent(t *testing.T) {
	s := brnDecided(t)
	dsn := pgstore.NewTestDatabase(t)
	path := dsnFile(t, dsn)
	brnCollect(t, s, path)
	brnServe(t, s, dsn, path)
	ids := s.splServers(t)
	if len(ids) != 1 {
		t.Fatalf("the collection made %d servers, not one: %v", len(ids), ids)
	}
	var survivor, absorbed string
	for _, m := range s.standingMerges(t, "main") {
		survivor, absorbed = m.survivor, m.absorbed
	}
	if absorbed == "" {
		t.Fatal("the join left no merge in the identity history")
	}
	s.splIs(t, "collected", survivor, "src_a,src_b", "name=a-1", "serial_number=SN-1", "system_uuid=uuid-1", "hostname=h1.example.test")
	s.splIsMerged(t, "collected", absorbed, survivor)

	s.splRevert(t, absorbed)
	s.splApplied(t, "split", 1)
	s.splIs(t, "split", survivor, "src_a", "name=a-1", "serial_number=SN-1", "system_uuid=", "hostname=")
	s.splIs(t, "split", absorbed, "src_b", "name=b-1", "system_uuid=uuid-1", "hostname=h1.example.test", "serial_number=")
	for _, source := range []string{"src_a", "src_b"} {
		s.splRunClean(t, source)
	}
	s.splIs(t, "split and read again", survivor, "src_a", "name=a-1", "system_uuid=")
	s.splIs(t, "split and read again", absorbed, "src_b", "name=b-1", "serial_number=")
	if got := s.splServers(t); len(got) != 2 {
		t.Fatalf("the servers after the split: %v", got)
	}
}

// [REQ-2030]
// An earlier release kept two records of one thing apart (beta.3, upgrade_beta3_pg_test.go). The upgrade joins them and writes the merge, so that a decision of
// different splits them; a decision of different that is there before the upgrade keeps them two. The record b-1, which gives the keys of both, goes with the side of
// the key that comes first in the model (the serial number of a-1), and the object of the system uuid keeps the record of its own, b-3.
func TestBrnAJoinAnEarlierReleaseMadeGetsItsRecord(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("the decision changed before the upgrade=%v", changed), func(t *testing.T) {
			s := upbRig(t)
			upbBeta3(t, s, func() {
				if changed {
					ids := s.splServers(t)
					s.splDecide(t, s.splCandidate(t, ids["a-1"], ids["b-1"]), "different", "")
				}
				s.b.set("/servers", upbServerB("b-1", "uuid-1", "192.0.2.10", "SN-1"), upbServerB("b-2", "uuid-2", "192.0.2.21", "SN-3"), upbServerB("b-3", "uuid-1", "192.0.2.11", ""),
					upbServerB("b-5", "uuid-5", "192.0.2.40", "SN-4"), upbServerB("b-4", "uuid-2", "192.0.2.22", "SN-2"))
				s.splRun(t, "src_b")
			})
			before := upbNames(t, s.dsn)
			var second string // the object of the system uuid, which shows the name of one of its two records
			for _, name := range []string{"b-1", "b-3"} {
				if before[name] != "" {
					second = before[name]
				}
			}
			upbUpgrade(t, s)
			if !changed {
				s.splIsMerged(t, "upgraded", second, before["a-1"])
				s.splRevert(t, second)
				s.splApplied(t, "split", 1)
			}
			ids := s.splServers(t)
			if ids["a-1"] != before["a-1"] || ids["b-3"] != second {
				t.Fatalf("the servers: %v, before the upgrade %v", ids, before)
			}
			s.splIs(t, "two", ids["a-1"], "src_a,src_b", "name=a-1", "serial_number=SN-1")
			s.splIs(t, "two", second, "src_b", "name=b-3", "system_uuid=uuid-1", "hostname=h-b-3.example.test", "serial_number=")
		})
	}
}
