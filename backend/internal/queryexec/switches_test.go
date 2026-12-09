package queryexec

import (
	"context"
	"testing"
)

// [REQ-586]
// Turning a saved query or a statement off cancels the calls of it that run now, says how many, and leaves the others alone; turning it on again
// refuses nothing more and cancels nothing.
func TestTurningAQueryOffEndsTheCallsThatRunNow(t *testing.T) {
	sw := NewSwitches()
	saved, cancelSaved := context.WithCancel(context.Background())
	other, cancelOther := context.WithCancel(context.Background())
	stmt, cancelStmt := context.WithCancel(context.Background())
	defer cancelSaved()
	defer cancelOther()
	defer cancelStmt()
	doneSaved := sw.track("q1", "h1", cancelSaved)
	doneOther := sw.track("q2", "h2", cancelOther)
	doneStmt := sw.track("", "abcd", cancelStmt)
	defer doneOther()

	if n := sw.KillSaved("q1"); n != 1 {
		t.Fatalf("one call of q1 runs: %d", n)
	}
	if saved.Err() == nil || other.Err() != nil || stmt.Err() != nil {
		t.Fatalf("only the call of q1 is ended: %v %v %v", saved.Err(), other.Err(), stmt.Err())
	}
	if !sw.Killed("q1", "") || sw.Killed("q2", "") {
		t.Error("q1 is off and q2 is not")
	}
	if n := sw.KillHash("ABCD"); n != 1 || stmt.Err() == nil {
		t.Fatalf("a statement is turned off by its hash, whatever the case: %d", n)
	}
	doneSaved()
	doneStmt()
	if n := sw.KillSaved("q1"); n != 0 {
		t.Fatalf("a call that is over is not ended again: %d", n)
	}
	sw.RestoreSaved("q1")
	sw.RestoreHash("abcd")
	if sw.Killed("q1", "") || sw.Killed("", "abcd") {
		t.Error("on again")
	}
	if s, h := sw.Off(); len(s) != 0 || len(h) != 0 {
		t.Errorf("nothing is off: %v %v", s, h)
	}
}
