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
	if err := s.db.QueryRow(`SELECT survivor, absorbed FROM dup_merge WHERE state = 'merged'`).Scan(&survivor, &absorbed); err != nil {
		t.Fatalf("the join left no record of a merge: %v", err)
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
// An earlier release joined the two objects without a record. The upgrade writes the record, so that a decision of different splits them.
func TestBrnAJoinAnEarlierReleaseMadeGetsItsRecord(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("the decision changed before the upgrade=%v", changed), func(t *testing.T) {
			s := brnDecided(t)
			dsn := pgstore.NewTestDatabase(t)
			path := dsnFile(t, dsn)
			brnCollect(t, s, path)
			db := cvgSQL(t, dsn)
			var absorbed string
			if err := db.QueryRow(`SELECT absorbed FROM dup_merge`).Scan(&absorbed); err != nil {
				t.Fatal(err)
			}
			// an earlier release left the keys on one object and nothing else
			for _, stmt := range []string{`DELETE FROM s_1.identity_event`, `DELETE FROM s_1.object WHERE retired_seq IS NOT NULL`, `DELETE FROM dup_merge`} {
				if _, err := db.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			if changed {
				brnDecideDifferent(t, s, absorbed)
			}
			brnServe(t, s, dsn, path)
			if !changed {
				splWait(t, "the record is written", nil, func() bool {
					var n int
					if err := s.db.QueryRow(`SELECT count(*) FROM dup_merge WHERE state = 'merged'`).Scan(&n); err != nil {
						t.Fatal(err)
					}
					return n == 1
				})
				s.splRevert(t, absorbed)
			}
			s.splApplied(t, "split", 1)
			ids := s.splServers(t)
			if len(ids) != 2 {
				t.Fatalf("the servers: %v", ids)
			}
			s.splIs(t, "split", ids["a-1"], "src_a", "name=a-1", "system_uuid=", "hostname=")
			s.splIs(t, "split", ids["b-1"], "src_b", "name=b-1", "serial_number=")
		})
	}
}
