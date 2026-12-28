package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// A collection and the applying of a decision at the same time (ADR-0265). The data is made up.

// cvgHold makes the next run that computes stop before it applies, at the table of its differences, and gives what lets it go on.
func (c *cvgCase) cvgHold(t *testing.T) (waiting, release func()) {
	t.Helper()
	hold, err := c.s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hold.Rollback() })
	if _, err := hold.Exec(`LOCK TABLE ` + pgschema.Qualified(c.s.mprSchema(t), pgschema.TableIngestDiff) + ` IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	waiting = func() {
		splWait(t, "the computing waits for the table", nil, func() bool {
			var waits bool
			if err := c.s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waits); err != nil {
				t.Fatal(err)
			}
			return waits
		})
	}
	release = func() {
		if err := hold.Rollback(); err != nil {
			t.Fatal(err)
		}
	}
	return waiting, release
}

// A run of a collection that looked at the KG before a merge applies what it computed after the merge: here it read a changed record of the server that is absorbed, so it
// writes that record as bound to it, over any mark made while it computed. The range of the merge is marked and computed by a run that computes after that one, so the
// record, its values and its link are on the server that stays.
//
// [REQ-2035]
func TestCvgWhatARunComputedBeforeAMergeAndAppliedAfterItIsComputedAgain(t *testing.T) {
	c := cvgWorld(t)
	ids := c.s.splServers(t)
	candidate := c.s.splCandidate(t, ids["a-1"], ids["b-1"])
	waiting, release := c.cvgHold(t)
	c.data.b[0].host, c.data.b[0].rack = "h1x.example.test", "T2"
	c.s.cvgPublish(c.data)
	run := irwRunID(t, c.s.splCall(t, http.MethodPost, "/v1/sync-runs", splKeyOf("run"), `{"kg":"main","source_id":"src_b"}`))
	waiting()
	c.s.splDecide(t, candidate, "same", ids["a-1"])
	splWait(t, "the merge is applied while the run computes", nil, func() bool {
		var n int
		if err := c.s.db.QueryRow(`SELECT count(*) FROM dup_merge WHERE state = 'merged' AND moves IS NOT NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	})
	release()
	if done := c.s.splAwait(t, run); irwAt(done.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the run of the collection: %s", done.text)
	}
	c.reads++
	c.opened["src_b/b-1"] = cvgOpened{content: fmt.Sprintf("%+v", c.data.b[0]), at: c.reads}
	c.absorbed[ids["b-1"]] = []string{"src_b/b-1"}
	c.note("b-1 has another host and rack, read while it is merged into a-1")
	c.s.splApplied(t, "merge", 1)
	c.same(t, 1, 1, "merged while a run computed")
}
