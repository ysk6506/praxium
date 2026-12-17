package main

import (
	"testing"
	"time"
)

// patienceFactor is how many times its quiet-machine time a test waits for something that must happen (a server that listens or
// stops) before it calls the wait a hang.
const patienceFactor = 8

// patience is the wait of a test for a thing that must happen, as a channel that fires when the wait is over: base is the time the
// thing takes on a quiet machine, with room, as the test is written. A fixed number of seconds is a guess about how fast the
// machine is, and it was a bad one once the tests ran beside each other and beside the tests of other packages on a runner with
// four CPUs: the start of a server that takes a second alone took more than 30 seconds, and a test failed for it (ADR-0258). The
// wait is patienceFactor times base. A thing that never happens still fails its own test with its own message, well before the
// time `go test` gives the package (-timeout) is over.
func patience(t testing.TB, base time.Duration) <-chan time.Time {
	t.Helper()
	return time.After(patienceTime(t, base))
}

// patienceTime is the time of a patience: for a client that fails a call that does not answer, which is a hang too.
func patienceTime(t testing.TB, base time.Duration) time.Duration {
	t.Helper()
	return base * patienceFactor
}

func TestPatienceIsLongerThanItsBase(t *testing.T) {
	if got := patienceTime(t, 10*time.Second); got != 80*time.Second {
		t.Fatalf("a patience of 10 s is %v, not %d times as long", got, patienceFactor)
	}
	select {
	case <-patience(t, time.Millisecond):
	case <-time.After(2 * time.Second):
		t.Fatal("a patience of a millisecond did not end within two seconds")
	}
}
